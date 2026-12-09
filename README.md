## Kosm

Kosm is a prototype PaaS for deploying stateless HTTP services on Socrat. Run
`kosm deploy` from an application repository with a Dockerfile and `app.toml` or
`kosm.toml`. Kosm pushes the image to Harbor and provisions an HTTPS endpoint.

See the [initial specification](specs/22-11-2026-initial.md) for the architecture.

### Install the CLI

With Go 1.24 or newer and [just](https://github.com/casey/just) installed, run `just install` from the root of
this repository. Add `GOBIN` (by default `$(go env GOPATH)/bin`) to your
`PATH`, then run `kosm --help`.

### Deploy through the API

With the [remote deployment overlay](install-remote/SETUP.md) installed, use
`kosm login` once per session and run `kosm deploy` in your app repository.
The API uses Authentik and builds the image remotely. Set `KOSM_API_URL` to use
another HTTPS API endpoint.

### Install the sandbox on Socrat

The installation uses one trusted sandbox namespace, `kosm-test`. Anyone with
the developer role can deploy code and read application logs across that
namespace. Assign the role only to operators who already trust each other's
workloads. The default runtime accepts Linux amd64 images from the dedicated
Harbor project. Application containers must use a non-root user and return an
HTTP success response at `/` on the declared port.

#### Publish the controller

Use the private `kosm` project at `harbor.socrat.alchemmist.xyz`. Give the CI
robot pull and push access, and use a separate pull-only robot for the cluster.
Set `HARBOR_USERNAME` and `HARBOR_PASSWORD` in the Kosm repository's Actions
secrets using the CI robot's full name and secret.

Set `HOMELAB_DEPLOY_KEY` to the Homelab write deploy key after the first
installation. **Publish and deploy** runs on pushes to `main` and can also
be dispatched manually on `main`. It publishes the Linux amd64 controller
and API images, then records both digests in one Homelab commit. Argo CD
syncs that commit using the Application's configured overlay. For a first
installation, dispatch with `deploy` disabled and use the digests from the
run summary in the installation PR.

#### Open the homelab PR

Add `deploy/argocd/apps/kosm.yaml`. Replace the revision and digest
placeholders with the values from the previous step.

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: kosm
  namespace: argocd
spec:
  project: default
  source:
    repoURL: https://github.com/markmelix/kosm.git
    targetRevision: KOSM_COMMIT_SHA
    path: install
    kustomize:
      images:
        - harbor.socrat.alchemmist.xyz/kosm/controller=harbor.socrat.alchemmist.xyz/kosm/controller@sha256:CONTROLLER_DIGEST
  destination:
    server: https://kubernetes.default.svc
    namespace: kosm-test
  syncPolicy:
    automated:
      prune: false
      selfHeal: true
```

Public service hostnames must be admitted through Socrat's managed public-web
mechanism. The controller sandbox can be installed before public DNS admission.

After Argo creates the namespace, create the pull secret from a dedicated
Docker config containing only the pull robot credentials. Bind the developer
role to an existing Kubernetes identity. Run these once as the cluster operator.

```sh
kubectl -n kosm-test create secret generic kosm-harbor-pull \
  --type=kubernetes.io/dockerconfigjson \
  --from-file=.dockerconfigjson="$KOSM_PULL_DOCKER_CONFIG"
kubectl -n kosm-test create rolebinding kosm-developers \
  --role=kosm-developer --user="$KOSM_KUBE_USER"
kubectl -n kosm-test rollout status deployment/kosm-controller --timeout=180s
dig +short hello.apps.socrat.alchemmist.xyz
```

#### Ship the test application

Build the CLI from Kosm and run it from the test-app repository root. The CLI
uses the current kubeconfig context and the Docker build identity from
`docker login` when `KOSM_LEGACY=1` is set.

```sh
go build -o /tmp/kosm ./cmd/kosm
cd ../test-app
export KOSM_LEGACY=1
/tmp/kosm validate
/tmp/kosm deploy
curl -fsS https://hello.apps.socrat.alchemmist.xyz/
/tmp/kosm status
/tmp/kosm logs
```

The expected response body is exactly `Hello world`. Rebuild after changing the
application to exercise a rolling update. Use `kosm rollback` to restore the
last successful configuration and `kosm destroy` to remove the service and its
owned runtime resources. Image tags remain subject to Harbor retention.
Certificate Secrets follow cert-manager's retention settings. Argo owns the
installation resources. Each application has a `KosmService` that stores its
desired configuration and the two most recent successful configurations.

## Contributing

### Issues and pull requests

- Start issue and pull request titles with a capital letter. Examples include
  `Support custom domains` and `Add remote deployment`.
- Start description headings at `###` and use `####` for subsections. Add one
  `#` for each deeper level. If a description needs only one heading, omit it.
- Omit routine verification commands and passing results from descriptions.
  Mention failed or pending checks that affect review or rollout.
- Make every repository change through a pull request. Create a short,
  descriptive branch before editing, such as `basic-prototype`. Skip branch
  prefixes such as `feat/`. Push the branch and open a PR once the changes
  are ready to share.
- Describe the change in the PR and link the relevant issue when one exists.
  Leave the PR open for review unless a merge has been requested.

### Commits

- Start every commit subject with an imperative verb in its base form, such
  as `add`, `fix`, or `make`. Keep the entire subject lowercase and skip
  prefixes such as `feat:`.
- Limit the subject to 50 characters, including the space and
  `(#<number>)` suffix when present.
- Describe one main action. For a PR with several changes, use the primary
  change in the squash subject and cover the rest in the PR description.
  Include the project name only when it improves clarity.

### Merging

- When authorized to merge into `main`, use **Squash and merge**. End the
  subject with the PR number in `(#<number>)` format. For example, use
  `add authenticated remote deployment (#5)`.
- Clear the squash commit body. After merging, verify the subject and empty
  body on `main`.
- Switch to `main` and delete the source branch locally and on `origin` after
  checking that each ref still points to the merged PR head. If either has
  new commits, keep that ref and report the divergence.
- Ask before force-pushing.
