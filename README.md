## Kosm

Kosm is a PaaS for effortless service deployment on [the Socrat cluster](https://github.com/alchemmist/homelab).

### Install

Clone this repository and run `just install` from its root with Go 1.26.12 or
later and [just](https://github.com/casey/just) installed. The command builds
`kosm` into `GOBIN`, or into `bin` under the first directory in `GOPATH` if
`GOBIN` is unset. Add that directory to your `PATH` and run `kosm --help`.

### Deploy

Create `kosm.toml` next to your `Dockerfile`:

```toml
version = 1

[service]
name = "hello"
port = 8080
```

The service name becomes part of the URL. Run the container as a non-root
user, listen on the declared port on all interfaces, and return a successful
HTTP response at `/`. Add local secrets and unnecessary build files to
`.dockerignore` before uploading the build context.

From the app directory:

```sh
kosm validate
kosm login
kosm deploy
```

Open the URL printed by `kosm login` to sign in. Deployment builds the image
remotely and prints the service URL when ready. Run `kosm deploy` again to
publish an update.

### Manage a service

Run these commands from the directory containing `kosm.toml`.

| Command         | Action                                   |
| --------------- | ---------------------------------------- |
| `kosm status`   | Show rollout status, image, and URL.     |
| `kosm logs`     | Follow application logs.                 |
| `kosm open`     | Open the service URL in your browser.    |
| `kosm rollback` | Restore the previous successful release. |
| `kosm destroy`  | Remove the service.                      |

### MCP

Add `https://mcp.kosm.socrat.alchemmist.xyz/mcp` to your MCP client as a
Streamable HTTP server and sign in with OAuth. In Codex CLI, add the server
with Dynamic Client Registration (DCR) and complete sign-in in your browser.

```sh
codex mcp add kosm --url https://mcp.kosm.socrat.alchemmist.xyz/mcp --oauth-client-registration dcr
```

If you already added the server and sign-in failed with `invalid_client`
and `client metadata document returned HTTP 403`, retry the login with DCR.

```sh
codex mcp login kosm --oauth-client-registration dcr
```

To find out what you can do through Kosm MCP, ask your agent directly. For
example, ask “What can you do with Kosm MCP?”

### PostgreSQL

If your operator has enabled PostgreSQL, add a binding in `kosm.toml` and set
`cluster` to the name they provide:

```toml
[postgres]
enabled = true
cluster = "preview-db"
```

Read `KOSM_POSTGRES_DSN` in your app. It includes TLS verification and the path
to the mounted CA. By default, destroying the service preserves the database.
Set `retention = "delete"` when first requesting a disposable database.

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
- Run `just test`, `just lint`, and `just fmt-check` before opening a PR.

### Versioning

| Component                         | Version                                                                                                               |
| --------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| CLI                               | Public releases use [SemVer](https://semver.org/) tags such as `v0.1.0`.                                              |
| API implementation and controller | Builds from `main` are identified by their source commit and image digests.                                           |
| HTTP API                          | The URL prefix, currently `/v1`, identifies the CLI–server protocol. Breaking changes require a new protocol version. |
| App manifest                      | The `version` field, currently `1`, identifies the format of `kosm.toml`.                                             |

### License

Kosm is licensed under [Apache License 2.0](LICENSE).
