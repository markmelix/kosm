## PostgreSQL bindings

Add this section to `kosm.toml` to request one empty PostgreSQL database on an existing cluster:

```toml
[postgres]
enabled = true
cluster = "preview-db"
retention = "delete"
```

The app reads `KOSM_POSTGRES_DSN` from its environment. Use a driver that supports the PostgreSQL URI parameters `sslmode=verify-full` and `sslrootcert`. Run migrations in the app. A redeploy or rollback keeps the binding; it does not revert schema changes.

`delete` is for disposable previews. On destroy, Kosm waits for database deletion before dropping the role. The default, `retain`, leaves the database and owner for operator recovery but disables login. In either case Kubernetes collects the app Secret. A recreated service gets a fresh identity, even with the same name. The cluster and retention choice are immutable once attached. Back up retained data separately.

### Operator setup

The default installation does not enable provisioning. The first provider targets CloudNativePG with PostgreSQL 16+ and the `postgresql.cnpg.io/v1` Database CRD. The application manifest does not contain Kubernetes namespace names, credentials or endpoints.

Use a separate Kosm namespace and controller per trust boundary. The API authorizes a group for the entire namespace, not individual services. Do not mix untrusted projects or allow users to write Secrets, workloads, finalizers or database objects directly. Reserve `kosm_` roles and databases and `kosm-` Database objects for the provider. Names derive from the namespace and service UID.

1. In the database cluster, configure a dedicated `kosm_provisioner` login with access to the maintenance database `postgres`, not a superuser or role administrator. A DBA installs [postgres.sql](postgres.sql) once there. It grants the login only the function needed to manage generated roles. Review this privileged function and its owner before use. The controller does not edit the Cluster or use the DBA account.
2. Enforce the following `pg_hba` rules **before** broad client allow rules. Restrict source ranges and network policies to the intended pods. Require TLS for the provisioner as well. Test both authorized and denied connections before onboarding workloads. The function also revokes PUBLIC privileges on provisioned databases; that alone does not restrict connections to other databases.

   ```text
   hostssl sameuser +kosm_apps all scram-sha-256
   host all +kosm_apps all reject
   ```

3. Update the Kosm CRD and binaries together. Grant only the controller service account `patch` on `kosmservices` and `create` on Secrets in the workload namespace, plus `get`, `create`, `delete` on `databases.postgresql.cnpg.io` in the provider namespace. Scope writes to the reserved objects and allowed clusters with admission policy, or isolate the provider namespace. The controller never needs to read app Secrets. Allow the controller and app pods to reach the writer and DNS.
4. Mount a controller-only Secret containing the following JSON and set `KOSM_POSTGRES_CONFIG` to its file path. Each key names a permitted CNPG cluster; `namespace` locates it. Supply the actual writer DNS name covered by its certificate, port and mounted CA certificate. Use a distinct random key with at least 32 bytes of entropy per target. Keep the key stable: it derives independent passwords for retry-safe provisioning. Do not change the target mapping, key or CA under existing bindings without a planned migration. Restart the controller after configuration changes.

   ```json
   {
     "preview-db": {
       "namespace": "databases",
       "host": "preview-db-rw.databases.svc",
       "port": 5432,
       "caFile": "/etc/kosm/preview-db/ca.crt",
       "user": "kosm_provisioner",
       "password": "<from the secret manager>",
       "key": "<independent random derivation key>"
     }
   }
   ```

5. Set the API's `KOSM_POSTGRES_CLUSTERS` to the corresponding comma-separated names. The API validates before building; the controller independently enforces its target map. Keep both configurations available until all bindings have been finalized. If cleanup stalls, inspect the Database state and provider connectivity rather than removing the finalizer.

### Acceptance

Run `bash scripts/test-postgres.sh` as a non-root user with local PostgreSQL 16+ binaries, OpenSSL, Python 3 and Go. It starts an isolated PostgreSQL server with TLS and models the Kubernetes and CNPG operations in memory. It does not exercise a live Kubernetes operator.

Before enabling previews on a real cluster, deploy two distinct services on one target. Write a row into each, confirm both cross-connections fail, redeploy one and read its row again. Destroy that disposable service, confirm its database and role disappear, and read the survivor's row. Verify retained data and disabled login separately.
