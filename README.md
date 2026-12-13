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

Run `just fuzz` for a 15-second native Go fuzz test of build context extraction. `just test` also runs the seed cases.

Run `just lint-py` for strict Ruff linting and `just fmt-py-check` for a read-only Python format check. `just fmt` also formats Python.

With uv installed, use `just lint-dockerfile` to lint `Dockerfile` and `Dockerfile.api` with Hadolint. No project images are built.

Install Lychee 0.24.2 and run `just links-check` to check local references and public URLs across documentation, source, and configuration files.

Run `just test-integration` for the [isolated Kubernetes integration suite](tests/README.md).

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
