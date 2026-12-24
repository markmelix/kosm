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

The root `kosm.toml` contains an ordered list of `[[modules]]` and named
`[services.NAME]` tables. A module has a unique `name`. With only a name,
Kosm looks up a built-in module. The built-in `argo-cd` installs the Argo CD
release pinned in the Kosm distribution into the `argocd` namespace. An
operator may instead configure a `path` to a local Kustomize directory or a
local Helm `chart`, a target `namespace` and an optional `values` file from
the same checkout. Kosm
renders Helm charts with the module name as the release name and reconciles
the rendered Kubernetes objects. A service has an OCI `image`
pinned by digest and an HTTP `port`. The operator configures a single
workload namespace and image prefix for this stack. The single-service manifest and imperative application API remain available
in separately authorized environments. The manifest has no schema version.
Kosm ignores a legacy top-level `version` key.

Kosm fetches a fresh checkout for each job, validates the declaration, renders
all modules, and applies modules in file order before services. It uses
server-side apply under `kosm-platform` with conflicts surfaced as job
failures by default. A module may set `force_conflicts = true` to take over
the fields it declares after the former reconciler has been stopped. There is no object pruning. If an apply fails after a write, the
next run retries from Git. An applied commit in the job log means Kubernetes
accepted the writes. Use the individual controllers' status to check rollout
readiness. Revert through Git to recover the prior declaration. Deletion or
transfer of ownership is an explicit operator action.

### Bootstrap and permissions

Use the [platform installation procedure](../deploy/platform/INSTALL.md).
The job starts suspended and has no target permissions by default. Give
the job service account access only to resources the stack owns. Treat write
access to the selected Git branch and referenced dependencies as equivalent
to these Kubernetes privileges. Use reviewed commits and immutable external
references. For Git-owned service namespaces omit imperative API write
access. For existing workloads, prepare a resource-by-resource ownership
handoff before enabling writes.
