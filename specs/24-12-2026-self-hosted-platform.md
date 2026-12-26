## Self-hosted platform

Kosm owns the desired state of a Kubernetes platform, including Argo CD where
the operator uses it. A bootstrap installs the Kosm platform sync job and its
credentials. The job checks out an operator-owned Git branch and applies the
root stack declaration. Each target has one writer. For example, Kosm can
own Argo CD and declare its Applications, while Argo owns their child objects.
For a KosmService, the platform job owns the desired declaration and the
service controller owns its status and workload resources.

Issue [#99](https://github.com/markmelix/kosm/issues/99) is complete when
Socrat's cluster is managed through Kosm. The first slice attaches to an
existing Kubernetes cluster, installs Argo CD in a clean fixture, and
reconciles an image-backed test service without Socrat Cloud. Cluster creation,
production adoption, private Git sources and developer environments are
separate slices.

### Stack declaration

The root `kosm.toml` contains one top-level table per component. The
table name identifies the component. A table with an OCI `image` pinned by
digest and an HTTP `port` declares a service. Other tables declare platform
modules.

```toml
[argo-cd]
enabled = true

[home]
chart = "charts/home"
namespace = "home"
values = "deploy/home/values.yaml"
```

The `[argo-cd]` table selects the latest stable upstream Argo CD Helm
chart and installs it into `argocd`. Kosm renders Helm values from named
settings for the endpoint, workloads, RBAC and notifications. It runs the
initialization hooks until the Argo Redis Secret exists. When an enabled
Authentik component declares its URL, Kosm derives the Argo OIDC issuer
and references its existing client Secret. Kosm registers the OAuth client and application in Authentik. When adopting,
it reuses the client ID from the running Argo CD ConfigMap and the Kubernetes
Secret. It refuses to overwrite an existing provider with a different
credential or callback. Set `apps = "deploy/argocd/apps/*"` under `[argo-cd]` to select the
Application manifests with a local glob. Explicit Application tables also
support single-file delegation. Kosm waits for the Application CRD before
applying those declarations. Disabling Argo CD also skips its Applications. A custom module supplies a `manifest` file or directory, a `path` to a
local Kustomize directory, or a local Helm `chart`, target `namespace`
and optional `values` file from the same checkout. A Helm module can set
`skip_hooks = true` to avoid replaying initialization hooks during adoption. Kosm uses the table
name as the Helm release name. Components are enabled by default. Setting
`enabled = false` skips reconciliation of that table without deleting its
resources.

The operator configures a single workload namespace and image prefix for
image-based services. The single-service manifest and imperative application
API remain available in separately authorized environments. The manifest
has no schema version. Kosm ignores a legacy top-level `version` key.

Kosm fetches a fresh checkout for each job, validates the declaration, renders
all modules, and applies modules in file order before services. It uses
server-side apply under `kosm-platform`, taking ownership of conflicting
fields. Stop any previous reconciler before enabling Kosm for its resources. There is no object pruning. If an apply fails after a write, the
next run retries from Git. An applied commit in the job log means Kubernetes
accepted the writes. Run `kosm-platform check` with the same configuration
to perform a server-side dry run in a cluster where the required APIs exist. Use the individual controllers' status to check rollout
readiness. Revert through Git to recover the prior declaration. Deletion or
transfer of ownership is an explicit operator action.

### Authentik

```toml
[authentik]
enabled = true
```

With the built-in chart, Kosm creates the runtime credentials in a Kubernetes
Secret, deploys Authentik and installs its bundled PostgreSQL. The cluster
must have persistent storage. Declare the existing database host and its Secret references to adopt
a production deployment. Kosm translates the module settings into the
official Helm chart and loads the declared blueprint and UI assets. In that case
Kosm preserves the existing runtime Secrets and database.

Declare the HTTPS Authentik URL and the Argo CD host to link the components.
Kosm uses the Authentik server's bootstrap API credential inside that pod.
The platform identity needs scoped permission to execute in that Deployment
and read or update the Argo CD OIDC Secret. The server dry run does not
write credentials or contact the Authentik API.

### Bootstrap and permissions

Use the [platform installation procedure](../deploy/platform/INSTALL.md).
The job starts suspended and has no target permissions by default. Give
the job service account access only to resources the stack owns. Treat write
access to the selected Git branch and referenced dependencies as equivalent
to these Kubernetes privileges. Use reviewed commits and immutable external
references. For Git-owned service namespaces omit imperative API write
access. For existing workloads, prepare a resource-by-resource ownership
handoff before enabling writes.
