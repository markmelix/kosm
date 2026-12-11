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
go build -o /tmp/kosm ./cmd/kosm-cli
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

- Make changes on a branch and open a PR. Explain the change and link the
  relevant issue.
- Start issue and PR titles with a capital letter.
- Use short branch names like `basic-prototype`.
- Start description headings at `###` and nest from there. Omit a lone heading.

### Commits

- Start with an imperative verb like `add`, `fix`, or `make`.
- Keep the subject lowercase, skip prefixes like `feat:`, and describe one
  main change.
- Use at most 50 characters, counting any issue or PR reference at the end
  (including its preceding space), such as `(#18)`.

### Merging

- Squash and merge with an empty commit body. End the subject with the PR
  number, as in `add authenticated remote deployment (#5)`.
- Delete the source branch from `origin` after merging.

### Quality checks

The Quality Graph declaration in `qg.yaml` runs graph validation first, then Go lint
and Go tests independently. Run `just test` to test all Go packages locally. With `just` and `uv` installed, run `just qg generate`
after editing the graph and commit the generated files. Use `just qg validate`
to check for drift. Run `just lint` to reproduce the CI lint check with the pinned Go toolchain. The pinned golangci-lint configuration checks new findings against
a fixed pre-rollout commit so existing debt does not block unrelated changes.

## Versioning

| Component | Version |
| --- | --- |
| CLI | [Semantic Versioning](https://semver.org/) tags such as `v0.1.0` identify public CLI releases. |
| API implementation and controller | Socrat builds from `main`. The source commit and image digests identify the deployed build. |
| HTTP API | The URL prefix (currently `/v1`) versions the CLI–server protocol. Compatible changes stay in that version. Breaking changes require a new API version and a transition for existing clients. |
| Application manifest | The `version` field (currently `1`) versions the `kosm.toml` or `app.toml` schema. Change it for incompatible format changes. |

The server should keep serving released CLI versions that use a supported API
version. If a feature needs a newer server, the CLI should report that
requirement clearly. The server and controller currently have no separate
SemVer release series.

## Releasing the CLI

From a clean `main` checkout, run `just release-patch`, `just release-minor`,
or `just release-major`. The command fetches `origin`, checks that local
`main` matches `origin/main`, and shows the proposed version and commits.
Confirm to push the tag. Use `just release-minor` for the first release,
`v0.1.0`.

The tag runs the Quality Graph against the tagged commit. Once it passes,
GitHub Actions prepares a draft release with CLI archives for Linux and macOS
(amd64 and arm64), Windows (amd64), a source archive, and `SHA256SUMS`. Open the
draft from the workflow summary, review the assets and notes, then publish it.

The draft groups changes under **Platform** and **Chores**. Each entry uses
the PR title when available and falls back to the commit subject. Entries
follow commit order from oldest to newest, and the first change in each group
determines the order of the sections.

Optionally set the Actions variables `LITELLM_BASE_URL` (the HTTPS API base URL)
and `LITELLM_MODEL`, and the Actions secret `LITELLM_API_KEY` to refine which
group each change belongs to. The generated notes are available immediately
and can be edited before publication.

Pushes to `main` still deploy the API and controller to Socrat. Publishing a CLI
release is independent of that deployment.

## License

Licensed under the [Apache License 2.0](LICENSE).
