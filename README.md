## Kosm

Kosm is a PaaS for effortless service deployment on [the Socrat cluster](https://github.com/alchemmist/homelab).

### Quick start

#### Install the CLI

Add `GOBIN` (usually `$(go env GOPATH)/bin`) to your `PATH`.

Then clone this repo and run `just install` from its root with Go 1.24+
and [just](https://github.com/casey/just) installed.

#### Deploy an app

In your app directory, add a `kosm.toml` next to your `Dockerfile`:

```toml
version = 1

[service]
name = "hello"
port = 8080
```

The service name becomes part of the HTTPS URL. Your container should run as
a non-root user, listen on the declared port on all interfaces, and return a
successful HTTP response at `/`.

Then authorize with `kosm login` and run `kosm deploy` to deploy your service.

### Contributing

- Use a short branch name such as `add-logs` and open a PR. Explain the
  change and link the relevant issue.
- Start issue and PR titles with a capital letter. Start description headings
  at `###` and omit a lone heading.
- Start commit subjects with an imperative verb such as `add` or `fix`.
  Use lowercase, skip prefixes, describe one change, and stay within
  50 characters including any issue or PR suffix.
- Squash and merge with an empty body and a PR suffix, as in
  `add deployment logs (#42)`. Delete the source branch from `origin`.

Run `just build` to build all Go packages, or `just build-cli` to write the CLI binary to `bin/kosm`. Run `just test`, `just lint`, and `just fmt-check` locally. Use `just fmt` to apply all configured formatters. Run `just lint-shell` to lint Shell files. Run `just lint-md` to lint Markdown files. Run `just lint-yaml` to lint YAML files. Run `just lint-toml` to lint TOML files.

Shell checks use uv to run pinned versions of ShellCheck and shfmt.

Markdown checks use Node.js 24 and npm.

YAML checks use Node.js 24, npm, and uv. Quality Graph validates its generated workflows separately.

TOML checks use uv to run a pinned version of Taplo.

Run `just vuln-check` to scan all Go packages for reachable vulnerabilities using the Go vulnerability database. The scan requires network access.

`just test` runs the root Go module tests with the race detector on pull requests, pushes to `main`, and tag releases. Local runs require a supported platform, cgo, and a C compiler.

Run `just fuzz` for a 15-second native Go fuzz test of build context extraction. `just test` also runs the seed cases.

Run `just lint-py` for strict Ruff linting and `just fmt-py-check` for a read-only Python format check. `just fmt` also formats Python.

With uv installed, use `just lint-dockerfile` to lint `Dockerfile` and `Dockerfile.api` with Hadolint. No project images are built.

Install Lychee 0.24.2 and run `just links-check` to check local references and public URLs across documentation, source, and configuration files.

Run `just test-integration` for the [isolated Kubernetes integration suite](tests/README.md).
Run `just test-e2e` for the [authenticated deployment scenario](tests/README.md#end-to-end-deployment).

Run `just kustomize-check` to render both `install` and `install-remote` without applying anything to a cluster.

If you edit `qg.yaml`, regenerate the CI files with `just qg generate` and check them with `just qg validate`.

#### Versioning

| Component                         | Version                                                                                                               |
| --------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| CLI                               | Public releases use [SemVer](https://semver.org/) tags such as `v0.1.0`.                                              |
| API implementation and controller | Builds from `main` are identified by their source commit and image digests.                                           |
| HTTP API                          | The URL prefix, currently `/v1`, identifies the CLI–server protocol. Breaking changes require a new protocol version. |
| App manifest                      | The `version` field, currently `1`, identifies the format of `kosm.toml`.                                             |

#### Releasing the CLI

On a clean, up-to-date `main`, run `just release-patch`, `just release-minor`,
or `just release-major`. Confirm the proposed tag and commit list. For the
first release, `just release-minor` creates `v0.1.0`.

After the tag passes Quality Graph, GitHub Actions creates a draft with CLI
binaries for Linux, macOS, and Windows, plus `SHA256SUMS`.
Review the draft and publish it when ready. Notes list platform changes
oldest first and use PR titles where available.

### License

Kosm is licensed under [Apache License 2.0](LICENSE).

### Optional PostgreSQL provider

Request one database in `kosm.toml`. The app receives `KOSM_POSTGRES_DSN` with `sslmode=verify-full` and a mounted CA. Omit `retention` to retain data by default.

```toml
[postgres]
enabled = true
cluster = "preview-db"
retention = "delete"
```

#### Operator prerequisites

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
