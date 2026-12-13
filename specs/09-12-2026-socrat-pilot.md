## Kosm PaaS: authenticated deployment and Socrat pilot specification

- **Status:** implemented in Kosm and staged for Socrat review. The live pilot is pending.
- **Date:** 9 December 2026
- **Repository:** `./kosm`
- **Related repositories:** `./repo` (Socrat infrastructure) and `./test-app` (pilot fixture)
- **Target cluster:** Socrat homelab
- **Primary implementation language:** Go
- **Previous specification:** [Initial product and architecture specification](22-11-2026-initial.md)

This specification records the implementation, decisions, deployment state, and
remaining acceptance work. It updates the initial specification where the pilot
has since made an explicit decision.

---

### 1. Objective

A developer with an approved Authentik account and the Kosm CLI can deploy a
stateless Dockerfile-based HTTP service from a local checkout:

```sh
kosm login
kosm deploy
```

The developer uses a personal login. The platform supplies Kubernetes access,
image building, registry access, HTTPS, and DNS. Once the sandbox suffix is
commissioned, new services and releases require no individual DNS records or
Homelab pull requests.

The pilot acceptance fixture is `test-app`. Its root response is HTTP 200,
`text/html`, and exactly the eleven bytes `Hello world`. It listens on 8080 in
a non-root BusyBox container.

---

### 2. Application declaration and naming

The CLI requires `kosm.toml` next to the `Dockerfile`.

```toml
version = 1

[service]
name = "hello"
port = 8080
```

The service name is the hostname's only application-controlled component.
`hello` becomes `hello.apps.socrat.alchemmist.xyz`. The platform owns the suffix.
There is no separate hostname field. Names are lowercase DNS labels, at most
40 characters, starting with a letter. Platform names including `kosm`, `api`,
and `controller` are reserved.

A service name identifies one service within the shared sandbox. A service
rename creates a different service identity and URL. Ordinary changes to
application content need no change to the hostname or DNS. The fixed `hello`
response is used for first-deploy acceptance only.

---

### 3. Architecture and ownership

```text
Developer CLI
    │ HTTPS and Authentik access token
    ▼
Kosm API
    ├── mTLS ──► BuildKit ──► Harbor
    └── Kubernetes API ──► KosmService
                               │
                               ▼
                         Kosm controller
                               │
                               ▼
                    Deployment / Service / Ingress

Homelab Git ──► Argo CD ──► platform installation
```

Argo CD owns the platform installation, including the Kosm API, controller,
CRD and RBAC, and the separate BuildKit Application. The controller owns the
runtime resources of each user service and reconciles them from its
`KosmService`. Argo CD does not own those runtime resources. They use owner
references and a service UID label.

The controller uses the Kubernetes REST API directly with namespace-scoped
permissions. The API is a separate process and uses its own ServiceAccount in
`kosm-test`. The prototype does not require the developer to hold Kubernetes
credentials. The controller-only path remains available through
`KOSM_LEGACY=1` for installations where the HTTPS API has not been enabled.

---

### 4. CLI and API

The CLI provides `login`, `validate`, `deploy`, `status`, `logs`, `open`,
`rollback`, and `destroy`. `validate` operates locally. The API endpoint
defaults to `https://kosm.apps.socrat.alchemmist.xyz` and can be overridden with
`KOSM_API_URL`.

The deployment API exposes session validation, build and deployment,
service status, logs, and destruction. The CLI can also deploy an already
published image with `kosm deploy --image <repository@sha256:...>`. Images
must belong to the service's repository in the configured Harbor project.

The build path accepts one build at a time in the shared sandbox. The CLI
packages a context up to 32 MiB using root `.dockerignore` rules, excludes
Git metadata, and supports regular files and directories. Local secrets
must be excluded from the build context. The API has a ten-minute build
deadline. The CLI waits separately for rollout and checks the public HTTP
endpoint before reporting success.

---

### 5. Authentik and developer authorization

The Homelab Authentik chart mounts a blueprint that creates the `kosm`
application, the public `kosm-cli` client, and the `kosm-developers` group
and application binding. The client uses authorization code flow with PKCE,
an exact loopback callback at `http://127.0.0.1:43873/callback`, and the
existing authentication and MFA flow. No client secret is needed.

The issuer is `https://auth.socrat.alchemmist.xyz/application/o/kosm/`.
The API validates the signed token's issuer, audience, expiry, and group
claim. The CLI validates the login and stores the access token in a private
local session file tied to the API endpoint. Re-run `kosm login` when the
session expires.

The identity operator grants membership to approved personal accounts using
the existing Authentik access process. Group membership admits a user to one
trusted sandbox, including access to the services and logs of other sandbox
members. Per-user tenancy and isolation are future work.

---

### 6. Remote build service

BuildKit is an independent Argo CD Application named `kosm-buildkit`. k3s
schedules its single rootless worker on an amd64 node. It uses a bounded
ephemeral cache and CPU, memory, storage, and parallelism limits. The earlier
external-VM, Compose, and Ansible design was removed.

The builder exposes an internal ClusterIP on port 1234. Kosm reads its
address from the `kosm-builder` ConfigMap. A NetworkPolicy restricts incoming
connections to Kosm API pods in the sandbox and allows DNS and public IPv4
HTTP/HTTPS egress. The worker has no mounted Kubernetes API token. The
rootless worker runs with per-build process sandboxing disabled and is
restricted to trusted users and Dockerfiles.

Cert-manager manages the private CA and separate server and client
certificates. Argo sync waves order the issuer chain, leaf certificates, and
worker. The API uses the mounted client certificate and CA on each BuildKit
invocation. A server leaf renewal requires a worker rollout to load the
updated certificate. A CA change requires reissuing and verifying both
leaves before resuming builds.

The public Harbor endpoint reached from the workstation returned the
expected authentication challenge. BuildKit's own DNS view and HTTPS path
to Harbor still need live verification. If the registry resolves privately
inside the cluster, grant only the reviewed TCP/443 destination required by
the worker.

---

### 7. Harbor and image identities

Harbor is the existing registry at `harbor.socrat.alchemmist.xyz`. The private
`kosm` project exists and the developer has project administration access.
The CI push robot and GitHub Actions credentials have already been used
successfully.

The cluster integration references two Secrets in `kosm-test`:

| Secret              | Consumer                                          | Scope                   |
| ------------------- | ------------------------------------------------- | ----------------------- |
| `kosm-harbor-build` | Kosm API and its BuildKit client                  | Pull and push in `kosm` |
| `kosm-harbor-pull`  | Kubernetes image pulls for Kosm and its workloads | Pull in `kosm`          |

One pull/push robot can technically serve both paths. The two-secret design
separates write authority from runtime pulls. Harbor project access lets a
project administrator create robots. Creating the Kubernetes Secrets requires
separate namespace authorization. Credential values stay outside Git and chat.

Builds are published under the corresponding service repository, and the
runtime desired state uses immutable image digests. The API image runs as
UID/GID 65532, matching the group-readable registry configuration mounted by
the Pod. The controller image itself is pulled via `imagePullSecrets`.

---

### 8. Application lifecycle and rollback

A namespaced `KosmService` declares desired image digest and HTTP port. The
controller uses a rolling Deployment, ClusterIP Service, generated hostname,
and HTTP readiness on `/`. Runtime containers use a non-root identity,
drop capabilities, and receive no Kubernetes ServiceAccount token by default.

Status reports the observed generation, rollout phase, reason, and URL.
A successful rollout retains the current and previous successful
configurations in the custom resource's status.

- On a healthy current rollout, `kosm rollback` restores the previous
  successful configuration.
- On a failed or pending rollout, it restores the last successful one.
- The CLI submits the selected digest and port and waits for the replacement
  rollout. The image must still exist in Harbor.

Rollback is manual. Durable release history, automated rollback, and
progressive delivery remain future work. Argo Rollouts, if adopted, would
be under Kosm ownership. Rollback of the platform itself is an infrastructure
change through Git and Argo CD.

---

### 9. Platform release workflow

Kosm's manually triggered **Publish controller** workflow on `main` builds
and publishes the Linux amd64 controller and API images. It reports both
digests. The first-install workflow intentionally ends after publication.
It does not use a Homelab write deploy key or invoke Argo CD.

To release a platform revision:

1. Merge changes into Kosm `main` and publish both images.
2. Update the Homelab source revision and both digests. Refresh the local
   installation YAML snapshot if it changed.
3. Review the Homelab change and let Argo CD reconcile it after merge.

Homelab keeps the upstream installation YAML under `deploy/kosm/upstream`
with its source SHA. The offline integration suite forbids network access;
a remote Kustomize source caused it to fail before rendering. Homelab's
local snapshot normalizes a few YAML spellings without changing their meaning.
Base resources such as the CRD and RBAC are released with their compatible
controller and API. Regular application releases never need this workflow.

The current staged source is Kosm `30d2d118`, the merge of PR #6. Both images
were published in [the successful workflow run](https://github.com/markmelix/kosm/actions/runs/48076553961)
and referenced by digest in Homelab.

---

### 10. TLS and public ingress

The staged production baseline keeps the API at zero replicas and excludes
its public Ingress. Its activation overlay lives at `deploy/kosm-active`.
It enables the API, references the wildcard certificate, and selects shared
TLS for generated application Ingresses.

The public routing candidate uses anchored, one-label SNI passthrough for
`*.apps.socrat.alchemmist.xyz` on HOME, Moscow, and NL. The shared entrance
passes that traffic to the existing k3s Traefik over an internal Service.
Traefik routes the API and controller-generated application Ingresses by
hostname. The Moscow and NL opt-in flags default to false.

The controller can use a shared Certificate and Secret of the same name via
`KOSM_WILDCARD_CERTIFICATE=kosm-wildcard-tls`. It reads Certificate readiness
and points each application's Ingress at the shared Secret. When the option
is unset, per-service HTTP-01 issuance remains supported.

The wildcard certificate requires DNS-01. The staged Certificate references the
namespaced ACME Issuer `kosm-public-dns01`. The existing HTTP-01 issuer cannot
issue the wildcard. The remaining decision is where to publish the temporary
TXT at `_acme-challenge.apps.socrat.alchemmist.xyz`. Prefer narrowly scoped
update rights or delegation of that validation name to a provider with a
DNS API. This decision and its credential remain outside the staged code.

---

### 11. Managed wildcard DNS

The rejected initial design mapped the wildcard to a static HOME address.
That would continue returning HOME during a HOME outage. The adopted design
extends Socrat's managed public-web mechanism with one optional entry,
`*.apps.socrat`, for the entire suffix.

The selector tests two reserved names that share the same routing and TLS path:

- `kosm.apps.socrat.alchemmist.xyz`
- `canary.apps.socrat.alchemmist.xyz`

Both must return the expected `204` readiness response on the same entrance
before it is selected. The selector prefers HOME, then Moscow, then NL.
A previously validated answer is retained when every probe fails. A separate
verified snapshot protects against corruption of the main cache. When both
existing snapshots fail validation, the writer preserves the existing zone.
A cold start with no validated decision publishes no wildcard. Exact DNS
records retain their normal precedence.

Commissioning also checks `hello.apps.socrat.alchemmist.xyz` against its own
backend and verifies an unrelated name still follows its existing route.
`hello` is a fixture, not a permanent condition for new applications.

The active writer cohort, public zone, and entrance configuration have not
been switched to the staged wildcard. Adding the wildcard to the managed
cohort is the last one-time platform step, after route and TLS admission.
New application releases then need no DNS changes.

---

### 12. Public CoreDNS migration

Socrat uses internal CoreDNS in k3s to resolve cluster service names. The
public authority is a separate host service. During the migration, Knot
served port 53 while a CoreDNS shadow served the same parent zone file on
an alternate listener. The Socrat runbook now records the public port 53
handoff to host-managed CoreDNS 1.14.7 and the retirement of Knot. The
selector-backed renderer still produces the public zone file.

The migration kept the public delegation and address selection. Its
operational acceptance covers UDP and TCP, normal serial refreshes,
delegation, negative answers, and HOME VIP failover including cold standby
and return. DNS host changes continue to use the established operator
process.

The Kosm wildcard record uses the same rendered zone whether Knot or
CoreDNS serves it. The CoreDNS `file` plugin reads the rendered zone. It
does not by itself give cert-manager a way to publish the DNS-01 TXT.
Delegating the validation name keeps issuance independent of the authoritative
implementation. Moving the public DNS is separate infrastructure work and
is not a prerequisite for the Kosm pilot.

Sources: [Socrat public DNS runbook](https://github.com/alchemmist/homelab/blob/main/docs/network/public-entry/public-dns.md),
[CoreDNS file plugin](https://coredns.io/plugins/file/),
[cert-manager DNS-01](https://cert-manager.io/docs/configuration/acme/dns01/).

---

### 13. Review and implementation state

| Change                                                            | State at this snapshot                                            |
| ----------------------------------------------------------------- | ----------------------------------------------------------------- |
| [Kosm issue #2](https://github.com/markmelix/kosm/issues/2)       | Tracks the basic prototype and live test application              |
| [Kosm PR #3](https://github.com/markmelix/kosm/pull/3)            | Merged, CLI, controller, CRD and initial installation             |
| [Kosm PR #4](https://github.com/markmelix/kosm/pull/4)            | Merged, Harbor image publication workflow                         |
| [Kosm PR #5](https://github.com/markmelix/kosm/pull/5)            | Merged, Authentik API and remote BuildKit deployment              |
| [Kosm PR #6](https://github.com/markmelix/kosm/pull/6)            | Merged, shared wildcard certificate support                       |
| [Homelab PR #915](https://github.com/alchemmist/homelab/pull/915) | Open, changes requested, staged installation and wildcard routing |

Homelab #915's reviewed head at this snapshot is `8436572a`. All 31 executed
CI checks passed and CodeRabbit skipped its run. No review threads remain
unresolved. GitHub still records the human **Changes requested** review, so
the PR is awaiting renewed review. Previous CI fixes covered the Authentik
blueprint loader, YAML lint, the Authentik fixture pin, and remote Kustomize
downloads in the offline integration suite. The latest branch also includes
the upstream public CoreDNS changes and passing wildcard route parity tests.

The DNS regression tests and staged manifests were checked locally. Earlier
live probes reached no valid TLS endpoint for the API, second canary, or
`hello` on the three public entrances. There is no verified public wildcard
answer, issued wildcard certificate, or successful remote `kosm deploy` in
Socrat recorded here. The working session had no Socrat kubeconfig or
authenticated DNS operator context. Configuration artifacts and local checks
are separate from live acceptance.

---

### 14. Remaining commissioning steps

1. Obtain renewed Homelab review and merge the staged installation. Confirm the controller, Authentik blueprint, and BuildKit
   reconcile in Socrat.
2. Provision the Harbor Secrets in `kosm-test` and add approved users to
   `kosm-developers`. Confirm BuildKit can reach Harbor from its own DNS view
   and that its mTLS listener is ready.
3. Select and provision the scoped DNS-01 update path. Apply and verify
   `kosm-public-dns01`. Keep credentials outside Git. Existing GitOps can
   apply Kubernetes manifests, while changes to host DNS still use Socrat's
   established operator procedure.
4. Apply the reviewed activation and entrance overlays. Verify the wildcard
   Certificate, API readiness, and forced-IP HTTPS on HOME, Moscow, and NL.
   Create the test backend through an authorized staging path if public
   DNS is not yet available.
5. Opt the wildcard into the managed cohort only after admission. Verify
   the authoritative answers and independently test a synthesized service
   hostname and a pre-existing exact name.
6. From a developer machine, run `kosm login`, then `kosm deploy` from
   `test-app`. Confirm the URL returns `Hello world`. Repeat with a different
   service name to demonstrate that publication requires no Homelab change.

The target developer experience starts at step 6 after the platform has
been commissioned once. Coordinate who applies the infrastructure changes
without granting the developer DNS or Kubernetes administration rights.
Automating the host-side DNS rollout beyond the current process would be
a separate infrastructure decision.

---

### 15. Decisions and deferred scope

- Derive the application domain from `service.name`. Keep the manifest minimal.
- Use Authentik and a platform API for the ordinary user workflow.
- Let Argo manage Kosm and BuildKit. Keep application release state with Kosm.
- Build container images remotely and deploy immutable Harbor digests.
- Admit one managed wildcard suffix after verifying the shared route.
- Keep the certificate validation path independent of Knot versus CoreDNS
  where possible. Do not couple the Kosm rollout to the public DNS migration.
- Keep the first installation separate from a broad production DNS cutover.
- Keep multi-tenant isolation, durable release records, environments,
  progressive delivery, application secrets, databases, and persistent
  storage outside this sandbox pilot.
