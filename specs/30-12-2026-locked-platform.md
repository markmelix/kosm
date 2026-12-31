## Compile and deploy a platform stack

The operator commits the authored `kosm.toml` and generated `kosm.lock`.
The lock stores rendered Kubernetes objects, the runtime overlay path,
local input fingerprints, external source commits, image digests, and
delegated Application identifiers with content digests. The schema
version protects consumers from incompatible artifact formats.
Delegated controllers remain responsible for their own sources and child
resources. The lock captures the Application objects under Kosm ownership.

```sh
kosm render --runtime-overlay deploy/kosm-active
kosm render --check
kosm diff --locked --platform
kosm deploy --locked --platform
kosm status --locked --platform
kosm inspect argo-cd.ingress.issuer --explain
kosm resources
```

Rendering uses Git, Helm, kubectl's Kustomize renderer and `crane`. It
reuses previously resolved references when the corresponding selectors
stay the same. `kosm update harbor` refreshes mutable references for that
component. An explicit image digest remains authoritative. Versioned
upstream Argo CD and Authentik archives are verified before the compiler
uses them. Locked deployment consumes rendered objects without rerunning
a chart renderer or checking out external repositories. A Kubernetes
Secret with payload is represented by a reference, and its payload must
be provisioned separately. Review all authored chart values for credential
references before compiling and publishing a lock.

For product deployment, use an explicit `--namespace` with a
namespace-scoped Kubernetes identity. Kosm validates object scope and
restricts the allowed Kubernetes kinds. Kubernetes RBAC remains the
receiving authority. Use `--platform` from the operator context for
cluster-scoped resources and platform integrations.

### External repository

```toml
[socrat-home]
namespace = "socrat-home"
source = { repository = "https://git.example.test/team/home.git", ref = "refs/heads/main", declaration = "kosm.toml", component = "home" }
```

The referenced component supplies a local chart and its local values
from the repository at the resolved commit. The namespace must match
the parent declaration. A source may instead use `commit` with a full
Git SHA. A root declaration can also supply chart and values paths
relative to that external repository and omit `declaration` and
`component`. A branch change is consumed after an explicit update and
commit of the new lock. CI can compare a fresh render with the lock
before admitting it.

### Model and integration boundaries

A module instance can use a different name from its module type, such as
`[harbor-testing]` with `module = "harbor"`. Authentik, Argo CD, and
Rancher validate their current singleton constraints. CPU, memory, and
ephemeral storage use Kubernetes quantities and shared request and limit
validation. Hard node selection and soft node preference are separate.
Common ingress class and issuer live under `[defaults.ingress]`.
A database binding names a connection and gives the consumer's credential
reference. Probe thresholds and rollout disruption budgets are explicit
workload settings where supported.

Socrat supplies its Authentik generated blueprints and UI files through
generic assets. Rancher observer routing uses a Socrat-owned Helm
component whose values live in the root stack. The built-in Rancher
module installs the Rancher release.

### First adoption

The cutover Job reports its Git revision, reviewed desired-state
fingerprint, object inventory and targeted live diff. Values from
Secrets are excluded. Explicit adoption checks the expected Git
revision and the matching fingerprint before transferring field
ownership. Scheduled platform sync uses ordinary server-side apply and
surfaces conflicts. Its configuration can require a checked-in lock.

The Socrat pilot adopts existing storage and identity state. Its adoption step
requires the existing Argo CD Redis Secret. A fresh locked deployment
initializes the Redis Secret when absent, and other Secret references
require the corresponding bootstrap integration or an operator-restored
Secret. The pilot runbook provides the recovery
render and rollback procedure for the existing cluster.

### Named images

```toml
[images.backend]
ci = { repository = "ghcr.io/example/backend" }

[workloads.api]
image = { from = "backend" }
replicas = 3

[workloads.worker]
image = { from = "backend" }
replicas = 2
```

A workload can also use a literal image reference. A Helm component can
bind a named image with `artifact_bindings = { image = "backend" }` if
its image values accept repository, tag and digest. The compiler records
the actual rendered container slots that consume the image.

For an image built by Kosm, use
`build = { context = "backend", dockerfile = "backend/Dockerfile" }`.
Choose a full `repository`, or set `registry` with a repository path
relative to that registry. With neither, pass the platform repository
prefix using `--image-prefix`. `kosm build-image backend --output images.json`
builds the committed Git revision and records the digest from the push.
Docker uses its configured registry credentials. Runtime pull credentials
are supplied to Kubernetes separately.

For external images, use an `oci` source with a repository and an explicit
tag, digest, or both. Render reuses compatible locked resolutions.
`kosm update backend` refreshes a named image tag and `kosm update --all`
refreshes all mutable image tags. CI and build sources require explicit
results when first configured or explicitly refreshed.

```json
{
  "backend": {
    "repository": "ghcr.io/example/backend",
    "tag": "ci-123",
    "digest": "sha256:<64 hex digits>",
    "revision": "<full commit SHA>"
  }
}
```

`kosm render --results images.json` verifies results against Git HEAD by
default. `kosm release-image backend --results images.json --revision "$REVISION"`
starts from the approved lock, replaces the recorded container slots, and
lists affected workloads. Review and commit the resulting lock before
deploying it. Use `kosm diff --from-lock previous.lock` to compare chart
versions and image digests offline. Version ranges and release channels are outside this contract.

### Chart archives

Argo CD's `chart_version` and Authentik's `version` select Helm chart
versions. The compiler stores the chart repository, name, selected version
and archive SHA-256 in `kosm.lock`. Downloads for an existing resolution
are verified against that digest before Helm renders them. A changed
archive under the same version requires an explicit reviewed
`chart_sha256` constraint to authorize its bytes.
