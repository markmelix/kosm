## Set up authenticated remote deployment on Socrat

This overlay includes the existing controller and adds the HTTPS API at
`kosm.apps.socrat.alchemmist.xyz`. It serves one trusted sandbox. Every member
of `kosm-developers` can deploy code and read or remove any service in that
sandbox. Use a dedicated BuildKit worker for this trust group, outside the Socrat
cluster on a dedicated VM or build host. Dockerfiles execute code on that worker.
Use a private network, restrict inbound traffic to the API's egress addresses,
and allow build traffic only to the registries and package sources it needs.
The client and server authenticate each other with TLS. The BuildKit endpoint
has no public ingress.

### Configure Authentik

The Socrat Authentik blueprint creates the public provider `kosm-cli`, the
application `kosm`, and the admission group `kosm-developers`. Add approved
users to the group after the blueprint applies. The provider uses the
existing MFA flow, an RSA signing key, and the strict PKCE callback
`http://127.0.0.1:43873/callback`. Signed access tokens carry a `groups` claim.

For installations outside Socrat, configure an equivalent application using
the issuer and client ID specified in the API Deployment.

### Configure the builder

Provision a dedicated BuildKit v0.27.1 or compatible worker with a server
certificate whose DNS SAN is `kosm-buildkit`. Generate a separate client
certificate for the API, signed by the worker's trusted client CA. Keep server
and client private keys in their respective environments.

Run `buildkitd` with a TLS-only TCP listener on the worker's private interface.
For example, assuming the service account can read the referenced files:

```sh
buildkitd --addr tcp://PRIVATE_BIND_IP:1234 \
  --tlscacert /etc/buildkit/client-ca.crt \
  --tlscert /etc/buildkit/server.crt \
  --tlskey /etc/buildkit/server.key
```

Set `BUILDKIT_ADDR` to the reachable `tcp://PRIVATE_HOST:1234` address, and use
the existing pull-only robot for workloads. Use a project-scoped pull/push
robot for the API's build client. Its Docker config must contain the robot
auth entry for Harbor and be usable without an external credential helper.

Create these resources with the cluster operator after the namespace exists:

```sh
kubectl -n kosm-test create configmap kosm-builder \
  --from-literal=address="$BUILDKIT_ADDR"
kubectl -n kosm-test create secret generic kosm-buildkit-client \
  --from-file=ca.crt="$BUILDKIT_SERVER_CA" \
  --from-file=tls.crt="$BUILDKIT_CLIENT_CERT" \
  --from-file=tls.key="$BUILDKIT_CLIENT_KEY"
kubectl -n kosm-test create secret generic kosm-harbor-build \
  --type=kubernetes.io/dockerconfigjson \
  --from-file=.dockerconfigjson="$KOSM_BUILD_DOCKER_CONFIG"
```

### Publish and roll out

Run **Publish and deploy** on Kosm `main` with `deploy` disabled to publish
the controller and API for a first installation.
For a new installation, render `install/` at the source commit that published
both images and pin their digests using Kustomize's `images` entries.
For Socrat, refresh the vendored Kosm manifests when updating the Homelab
overlay. Point the overlay at the new vendored `install/` directory and pin
both image digests. Keep `kosm-harbor-pull` available in
`kosm-test`. Keep the API Ingress and public DNS records gated until the Socrat operator
admits the exact API hostname through the managed public-web mechanism.
To admit future applications without individual DNS changes, the public entrance
can admit the entire apps suffix through the managed Kosm canary. Provision a
DNS-01 Certificate and Secret with the same name in `kosm-test`, then set
`KOSM_WILDCARD_CERTIFICATE` to that name on the controller. The Certificate must
cover `*.apps.socrat.alchemmist.xyz`. Kosm uses the shared certificate for
each generated hostname and waits for it to be ready. Only the DNS publisher
and public entrance need a one-time platform change.

After Argo CD syncs, check `GET https://kosm.apps.socrat.alchemmist.xyz/healthz`.
Then use the CLI from a machine that can reach the API and Authentik:

```sh
kosm login
cd /path/to/test-app
kosm deploy
```

The client opens a loopback callback and prints the browser sign-in URL. Deploy
uploads up to 32 MiB of regular files using root `.dockerignore` rules and
excludes Git metadata. Put local secrets in `.dockerignore` before deploying.
The pilot runs one build at a time, with a ten-minute build deadline.

### PostgreSQL provider

#### Configure the provider

Provisioning is off by default. Use a dedicated CloudNativePG cluster with PostgreSQL 16+ and one trusted project per workload namespace. The controller login needs `CREATEROLE`, inherited membership in its generated roles and permission to execute `pg_control_system()` in `postgres`. These are cluster-wide responsibilities. Do not grant them on a shared production cluster without a separate privilege review. Never use a superuser.

In addition to the base controller Role, grant `patch` on `kosmservices` and `get,create` on Secrets in the workload namespace. Secret reads can expose unrelated credentials: isolate that namespace. In the provider namespace grant `get` on the selected CNPG Cluster and `get,create,delete` on CNPG Databases. Restrict resource writes with admission policy. Do not grant Cluster writes.

Reserve the generated role names and put these HBA rules before broader client rules, restricting source networks with network policies. Require TLS for the provisioner as well. Allow controller and workload connections to the writer. Verify its DNS name against the server certificate.

```text
hostssl sameuser /^kosm_[0-9a-f]{32}$ all scram-sha-256
host all /^kosm_[0-9a-f]{32}$ all reject
```

Before enabling the API, use an isolated CNPG staging installation to test two previews from the workload network. Check writes and reads on each, denial in both directions and denial to `postgres` and unrelated databases. Verify redeploy preserves a row, deletion removes only the disposable database and role, and retained sessions disconnect. Repeat after policy changes. For a local check, run `KOSM_TEST_POSTGRES=1 go test -count=1 ./internal/postgres` as a non-root user with PostgreSQL 16+ tools and OpenSSL on `PATH`. The test starts a disposable loopback-only server and simulates Kubernetes. It cannot replace the staging check.

Mount controller-only JSON at `KOSM_POSTGRES_CONFIG`. Set `sameUserIsolationVerified` only after verifying HBA with representative logins. This is operator attestation, not automatic HBA discovery. Use the actual `system_identifier` from `pg_control_system()` as a string. Set API `KOSM_POSTGRES_CLUSTERS` to the comma-separated list of approved names.

```json
{
  "preview-db": {
    "namespace": "databases",
    "host": "preview-db-rw.databases.svc",
    "port": 5432,
    "systemId": "<system identifier>",
    "sameUserIsolationVerified": true,
    "caFile": "/etc/kosm/ca.crt",
    "user": "kosm_provisioner",
    "password": "<from the secret manager>",
    "key": "<independent random 32-byte key encoded as hex>"
  }
}
```

#### Rotation and recovery

The controller verifies the writer identity before pinning the target. For an unchanged healthy service it checks Kubernetes resources every poll and rechecks SQL login and ownership every three minutes. Each target has at most four provisioner connections. If a previously bound retained Database resource disappears, restore the original data and resource before resuming; the controller will not create an empty replacement.

Back up the derivation key securely. Restart the controller with updated configuration, avoiding overlapping controllers. For CA rotation, distribute an overlapping trust bundle before changing the server certificate. A DSN or CA change creates a new immutable Secret and rolls the Deployment. Changing the key resets passwords; schedule downtime because old pods may lose access before the rollout finishes. Old Secrets remain until service deletion.

Rollback to an image without PostgreSQL pauses provisioning and omits the binding from the pod. It does not delete data. Redeploy with the same cluster and retention to resume. On destroy, `retain` disables login and drains sessions but leaves the database and owner for operator recovery. A new service gets a fresh identity. `delete` also requests CNPG deletion before dropping the role.

For `CleanupBlocked`, inspect the service status and restore the original Cluster UID, writer, system identifier and permissions. If a physical database outlives its Database resource, verify ownership and backups before restoring the matching CNPG resource for reconciliation. Never clear the finalizer just to unblock deletion.
