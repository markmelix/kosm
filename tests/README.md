## Kubernetes integration tests

Run `just test-integration` from the repository root with Go 1.24+, Docker
Engine (Linux containers with privileged mode), kubectl, Helm, Bash and
OpenSSL 3. Image pulls and the Helm chart require internet access. The CI
workflow runs the same script. `just test` stays fast and needs no cluster.

The runner creates a single-node kind cluster with its own kubeconfig, loads
local builds, and removes the cluster on exit. Testcontainers runs Distribution
on the node's loopback interface. The privileged BuildKit pod shares that
network so the builder and kubelet use the same registry. The Kustomize overlay
reuses the installation manifests and RBAC, replaces deployment-specific
settings and adds Dex and BuildKit. Certificates are temporary. HTTP tests use
Traefik via a loopback port forward, without DNS or hosts file changes.

The suite verifies OIDC discovery by the API, anonymous session rejection,
image policy, a BuildKit push, rollout, CLI status, HTTP routing, recovery of a
deleted Service and garbage collection after CLI destroy. It does not yet test
interactive login or an authenticated API build. Dex has no preconfigured users.

### Run against an existing fixture

Only use an isolated disposable cluster. This mode skips installation and
cluster removal. It creates workloads, builds images and deletes test resources.
Provide the same fixture contracts as the managed environment, including the
`kosm-test` namespace, builder pod, registry address, ingress service and test
domains. Put the compiled `kosm` CLI on PATH. From this directory run:

```sh
KOSM_TEST_KUBECONFIG=/absolute/path/to/config go test -count=1 -v ./integration
```

Without an explicit fixture or managed runner the suite skips, even if a
normal kubeconfig is present. The separate Go module keeps container runtime
dependencies out of the platform binaries.

### End-to-end deployment

Run `just test-e2e` for one complete remote deployment in a fresh cluster.
Use an amd64 runner: the remote builder currently targets `linux/amd64`.
The E2E overlay uses Keycloak instead of Dex to issue signed access tokens
with the CLI audience and developer group. The password and CA are generated
per run. The API and identity provider use HTTPS; the sample app uses HTTP.

The scenario runs in an unprivileged client pod without a Kubernetes token.
It follows the real `kosm login` URL, submits the login form and follows the
loopback callback. It then deploys a local Dockerfile through `kosm deploy`,
checks a unique response at the printed URL, verifies `kosm status`, runs
`kosm destroy` and waits for the route to return 404. Only the fixture setup
uses Kubernetes directly. Quality Graph runs this separately from integration
checks on pull requests and pushes to main.
