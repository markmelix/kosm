## Install platform sync

Use `deploy/platform` from the Kosm source commit whose image you plan to
run. The self-hosted image workflow records the OCI digests in its run
summary. Pin the platform image in an operator overlay. Make the published
GHCR packages readable by your cluster or configure registry pull credentials. Use Kubernetes
1.33 through 1.35 for the supplied kubectl 1.34 image.

The bootstrap installs a service account, source ConfigMap and suspended
CronJob in `kosm-platform`. The operator grants permissions and can run a
one-off Job before unsuspending the schedule. Keep the bootstrap accessible
outside the managed cluster so it can also restore Kosm.

### Configure the source

Set these keys on the `kosm-platform-source` ConfigMap through the overlay.

| Key                       | Value                                                  |
| ------------------------- | ------------------------------------------------------ |
| `KOSM_STACK_REPOSITORY`   | Public HTTPS Git URL without embedded credentials      |
| `KOSM_STACK_BRANCH`       | Reviewed branch containing `kosm.toml` at its root     |
| `KOSM_STACK_NAMESPACE`    | Workload namespace watched by the Kosm controller      |
| `KOSM_STACK_IMAGE_PREFIX` | Same permitted registry path as the service controller |

For a site with an existing Kosm runtime overlay, the external bootstrap
can optionally set `KOSM_STACK_RUNTIME_PATH` to its repository-relative
Kustomize directory. The platform job applies that overlay separately
from the stack. The platform job itself is installed and updated by the
operator bootstrap.

The namespace and image prefix are required if the stack has services. The
job service account needs create and patch on `kosmservices` there and the
permissions used by each module. Keep references to mutable Git branches
out of module dependencies. Place credentials in Kubernetes Secrets or
another secret store.

### Try Argo CD and an HTTP service

Copy [the example kosm.toml](../../examples/platform/kosm.toml) into the root
of a Git repository. The `[argo-cd]` table selects the latest stable Argo CD Helm chart and installs it into `argocd`. The service uses an immutable
public OCI image. Use a disposable Kubernetes
cluster for the example. Installing Argo CD's cluster roles and role
bindings requires cluster-level authorization from the operator.

Install the Kosm CRDs and workload controller from the same version. For
this Git-only example, the required source files are `deploy/crd.yaml` and
`deploy/sandbox.yaml`. Pin the controller image from the self-hosted
workflow. Set the workload controller's namespace, domain, and ingress
class for the cluster. Set `KOSM_IMAGE_PREFIX` to `docker.io/nginxinc`, unset
`KOSM_ISSUER` when testing without TLS, and remove unused Harbor pull-secret
references. Use an ingress controller available in the test cluster.

After applying the reviewed bootstrap overlay and permissions, run a job
from the suspended CronJob.

```sh
kubectl -n kosm-platform create job kosm-platform-first --from=cronjob/kosm-platform
kubectl -n kosm-platform wait --for=condition=complete job/kosm-platform-first --timeout=300s
kubectl -n kosm-platform logs job/kosm-platform-first
kubectl -n argocd rollout status deployment/argo-cd-argocd-server
kubectl -n kosm-test wait --for=jsonpath='{.status.phase}'=Ready kosmservice/nginx-unprivileged
```

Check the HTTP response through the ingress using the status URL. Enable
scheduled sync through the same overlay once verification passes. The
CronJob forbids overlapping scheduled runs. Wait for any manual job to
finish before enabling the schedule.
