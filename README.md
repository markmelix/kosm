# Kosm

Kosm is a prototype PaaS for deploying stateless HTTP services on Socrat. Run
`kosm deploy` from an application repository with a Dockerfile and `app.toml` or
`kosm.toml`. Kosm pushes the image to Harbor and provisions an HTTPS endpoint.

See the [initial specification](specs/22-11-2026-initial.md) for the architecture.

## Deploy through the API

With the [remote deployment overlay](install-remote/SETUP.md) installed, use
`kosm login` once per session and run `kosm deploy` in your app repository.
The API uses Authentik and builds the image remotely. Set `KOSM_API_URL` to use
another HTTPS API endpoint.

## Install the sandbox on Socrat

The installation uses one trusted sandbox namespace, `kosm-test`. Anyone with
the developer role can deploy code and read application logs across that
namespace. Assign the role only to operators who already trust each other's
workloads. The default runtime accepts Linux amd64 images from the dedicated
Harbor project. Application containers must use a non-root user and return an
HTTP success response at `/` on the declared port.

### Publish the controller

Use the private `kosm` project at `harbor.socrat.alchemmist.xyz`. Give the CI
robot pull and push access, and use a separate pull-only robot for the cluster.
Set `HARBOR_USERNAME` and `HARBOR_PASSWORD` in the Kosm repository's Actions
secrets using the CI robot's full name and secret.

Run **Publish controller** in GitHub Actions on `main`. The workflow pushes a
Linux amd64 image tagged with the source commit SHA. Copy the digest from the
run summary into the Homelab installation PR. GitHub Actions only publishes
the image, and Argo CD rolls it out after the Homelab change merges.

### Open the homelab PR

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

In the same PR, add `"*.apps.socrat": [HOME],` to `STATIC_A` in
`ansible/scripts/public_dns_zone.py`. Use the public DNS runbook
(`docs/network/public-entry/public-dns.md`) to verify an isolated wildcard
addition and roll out the rendered zone to the authoritative servers. The
wildcard points only at the HOME web entrance. Its Traefik picks up
`ingressClassName: traefik`, and the default solver of
`letsencrypt-http01` issues an individual certificate for each service. Verify
that the home provider serves the namespace and that external HTTP reaches it
before attempting issuance. This pilot depends on HOME availability.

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

### Ship the test application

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
