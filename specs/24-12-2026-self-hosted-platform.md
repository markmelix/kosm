## Self-hosted platform

[Issue #99](https://github.com/markmelix/kosm/issues/99) defines the goal.
Kosm should be the entry point for operating Socrat and should install on
another Kubernetes cluster without access to Socrat Cloud. The same
application declaration should work on Socrat Cloud and on a self-hosted
Kosm platform. Socrat Cloud adds managed operations and SRE support.

This specification supersedes the platform ownership boundary in the
[initial design](22-11-2026-initial.md). The implementation in
[Kosm #100](https://github.com/markmelix/kosm/pull/100) attaches to an
existing cluster. [Socrat #1080](https://github.com/alchemmist/homelab/pull/1080)
prepares the production ownership handoff. The handoff requires separate
acceptance in the running cluster.

### Ownership and bootstrap

Git records the intended production state. Kosm reconciles it using the
root `kosm.toml`. Each Kubernetes resource has one reconciler responsible
for its desired fields.

| Resource or responsibility                                                               | Owner                                         |
| ---------------------------------------------------------------------------------------- | --------------------------------------------- |
| Platform sync CronJob, its ServiceAccount, source configuration and grants               | Operator bootstrap                            |
| Direct platform components and delegated Argo CD Application declarations                | Kosm platform sync                            |
| Workload resources beneath a delegated Application                                       | Argo CD and the relevant Kubernetes operators |
| Desired spec of a Git-managed KosmService                                                | Kosm platform sync                            |
| Status and workload resources of a KosmService                                           | Kosm service controller                       |
| Host provisioning, externally operated DNS and network, secret custody and data recovery | Site operators and their existing tools       |

The [bootstrap](../deploy/platform/INSTALL.md) runs outside the ownership
boundary of the stack it starts. It installs versioned Kosm artifacts and
a suspended CronJob. The operator assigns permissions and configures the
reviewed Git source. The operator must be able to repeat bootstrap even
after losing the managed cluster.

The bootstrap can set `KOSM_STACK_RUNTIME_PATH` to a repository-relative
Kustomize overlay for Kosm's API, service controller, builder and related
runtime components. The sync Job applies this overlay separately from
the stack. In Socrat it points to `deploy/kosm-active`. This replaces the
old Argo CD Application for the Kosm runtime. The operator bootstrap still
owns the platform CronJob itself.

### Stack declaration

The root `kosm.toml` names each direct component in a top-level table.
A table with `image` and `port` declares a KosmService backed by an
immutable image digest. A platform module exposes a small set of
operator-facing options and derives implementation details where it can.
Settings specific to a site, such as domains, placement, resource budgets,
data endpoints and Secret references, remain explicit.

```toml
[authentik]
enabled = true

[argo-cd]
enabled = true
apps = "deploy/argocd/apps/*"
```

Components are enabled by default. `enabled = false` stops reconciliation
and leaves existing resources in place. Disabling Argo CD also skips its
delegated Application declarations. Kosm ignores a legacy top-level
`version` key. The single-service app manifest and imperative deployment
API remain available for environments where direct deployment is allowed.

Custom modules can use a `manifest` source, a Kustomize `path`, or a local
Helm `chart` with a target `namespace` and values. These provide a route
for site-specific integrations while the native component interfaces grow.
The root file describes the stack and can refer to blueprint contents,
renderer packages and other assets.

### Built-in components in the first migration

- **Argo CD.** Kosm renders the latest stable chart from the upstream Helm
  repository. An upstream chart release can change the next render without
  a Git change. Kosm derives chart values for ingress, placement, RBAC and
  notifications from the stack settings. It skips initialization hooks
  once the Redis Secret exists. The `apps` glob selects YAML Application
  declarations. Explicit Application tables also support single-file
  delegation. Kosm waits for the Application CRD before applying them.
- **Authentik.** The default module installs Authentik with bundled
  PostgreSQL and creates its runtime Secret. The cluster needs persistent
  storage. An adoption configuration can select the existing release,
  database and Secret references and preserve the site's blueprints and
  UI assets.
- **Argo CD and Authentik OIDC.** If the Authentik URL and Argo CD host are
  declared, Kosm derives the issuer and callback. It registers the client
  for a fresh installation. On adoption it reuses the client ID from the
  live Argo CD configuration and the existing Kubernetes Secret. It
  refuses mismatched credentials or callbacks instead of rotating them.
  This integration needs permission to execute in the Authentik server pod
  and read or update the Argo CD client Secret. Other OIDC clients continue
  under their site-specific workflows.
- **Harbor and Rancher.** Kosm translates the compact top-level tables into
  values for the reviewed chart implementations. Harbor preserves existing
  registry credentials, database trust and persistent volumes. Rancher
  retains its existing public entry and observer configuration. The
  adoption renders skip Harbor and Rancher lifecycle hooks.
- **Socrat homepage.** Kosm directly applies the existing chart with its
  current values. A later native service definition can replace this
  chart when it can express the same HTTP, configuration and placement
  requirements.

### Reconciliation today

1. The scheduled Job checks out the configured public HTTPS Git branch
   and logs the commit. It parses and validates the root stack.
2. On a write run it prepares required bootstrap resources, such as fresh
   Authentik credentials. It renders all component input before applying
   the main stack. Components are applied in declaration order before
   image-backed service declarations.
3. The Job uses Kubernetes Server-Side Apply with the `kosm-platform`
   field manager. It takes ownership of conflicting fields. The previous
   writer must be stopped before handoff.
4. Delegated Applications reconcile under Argo CD. KosmServices reconcile
   under the existing Kosm service controller, which builds Kubernetes
   objects in Go and writes them directly to the Kubernetes API. The
   platform Job also reconciles the Authentik link where configured.

`kosm-platform check` renders the same desired objects and sends a server
dry run. It requires the target APIs to exist and skips credential writes
and the Authentik API reconciliation. A successful apply means the
Kubernetes API accepted the writes. Confirm rollout readiness, service
responses and identity flows through their runtime checks.

If a run fails after some writes, the next run reconciles again from Git.
There is no object pruning. Removing a declaration stops writes and
leaves resources for explicit retirement. Reverting Git restores the
earlier desired configuration. Data restoration and the rollback of
external state use their own procedures.

### Production cutover

Deploy the bootstrap first and run a server dry run with the production
identity. Compare the rendered resources against the active release,
including image digests, placement, ingress and TLS, credential references
and persistent state. Stop the old writers before starting scheduled sync.

Socrat's old Argo root prunes Applications. Retire it without cascading
before merging the removal of its child Application declarations. The
Rancher Application has additional post-delete finalizers. Clear the
reviewed finalizers before retiring it to prevent cleanup hooks. The
[Socrat cutover plan](https://github.com/alchemmist/homelab/pull/1080)
covers these ordering constraints, live checks and rollback.

### Controller direction

Kubernetes requires API objects and accepts typed API writes. Rendering
intermediate YAML is an implementation choice. The platform Job currently
renders Helm and Kustomize inputs and uses `kubectl`. KosmService already
uses a controller with typed Kubernetes writes.

A candidate target is one `kosm-controller` binary with two
reconciliation loops. The stack loop observes Git revisions and
reconciles platform components and desired KosmService objects. The
service loop observes KosmService objects and reconciles their workloads
and status. Each loop has a distinct ownership boundary and retry
policy. The stack loop should report the accepted Git commit and
component conditions, reconcile dependencies in order and retry failed
components independently.

A trusted single-operator installation can run both loops in one
controller Deployment. A deployment that separates platform administration
from tenant workloads can run the same binary with only one loop enabled
per Deployment and grant a different ServiceAccount to each. In particular,
managing platform CRDs, RBAC and identity requires broader permissions
than reconciling workloads inside a project namespace. An external
bootstrap still installs and recovers the controller.

The operator interface remains `kosm.toml`. Use typed reconciliation
for Kosm-owned resources. Keep Helm or another existing renderer behind a
component adapter where it captures the lifecycle and version-specific
resources of an upstream product. A single controller can use both
methods. Changing the reconciliation loop does not require replacing
all existing charts.

### Further boundaries

First prove attachment and recovery on different existing Kubernetes
clusters. A later provisioning mode can create new clusters with a
bootstrap and provider adapters, then use the same attachment contract.
Hosts, external DNS, secrets and persistent data are separate dependencies
until their lifecycle is explicitly integrated.

The routing design should allow the platform operator to choose an
ingress or gateway implementation. Services should declare HTTP routing
intent and timeouts in a portable form where available. Validation should
report unsupported capabilities before applying changes. Those adapters
are outside the initial production handoff.

Developer environments remain a separate design in [#30](https://github.com/markmelix/kosm/issues/30).
The discussed workflows include starting only local dependencies while a
developer debugs the service, and swapping a feature-branch service into
a dedicated remote environment. The stack design should allow developers
to define which components a named environment includes. The first
platform handoff leaves `kosm dev` for later.
