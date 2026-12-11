## Kosm

Deploy stateless HTTP apps from a Dockerfile. Kosm builds the image remotely
and gives your app an HTTPS URL. You need access to a Kosm instance and the CLI.

## Quick start

### Install the CLI

Clone this repo and run `just install` from its root with Go 1.24+ and
[just](https://github.com/casey/just) installed. Add `GOBIN` (usually
`$(go env GOPATH)/bin`) to your `PATH`.

### Deploy an app

In your app directory, add a `kosm.toml` next to your `Dockerfile`:

```toml
version = 1

[service]
name = "hello"
port = 8080
```

The service name becomes part of the HTTPS URL. Your container should run as
a non-root user, listen on the declared port on all interfaces, and return a
successful HTTP response at `/`. Here is a minimal `Dockerfile`:

```dockerfile
FROM busybox:1.37.0
RUN mkdir /www && chmod 0755 /www && \
    printf 'Hello world' > /www/index.html && chmod 0644 /www/index.html
USER 65532:65532
EXPOSE 8080
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
```

Run these commands from the app directory:

```sh
kosm validate
kosm login
kosm deploy
kosm open
```

`kosm login` prints a browser sign-in link. The CLI defaults to the Socrat
instance. Set `KOSM_API_URL` before login to use a different HTTPS endpoint.
Use `kosm status` to check a rollout, `kosm logs` to follow logs, and
`kosm rollback` to restore the previous successful deployment.

## Contributing

- Use a short branch name such as `add-logs` and open a PR. Explain the
  change and link the relevant issue.
- Start issue and PR titles with a capital letter. Start description headings
  at `###` and omit a lone heading.
- Start commit subjects with an imperative verb such as `add` or `fix`.
  Use lowercase, skip prefixes, describe one change, and stay within
  50 characters including any issue or PR suffix.
- Squash and merge with an empty body and a PR suffix, as in
  `add deployment logs (#42)`. Delete the source branch from `origin`.

Run `just test` and `just lint` locally. If you edit `qg.yaml`, regenerate
the CI files with `just qg generate` and check them with `just qg validate`.

## Versioning

| Component | Version |
| --- | --- |
| CLI | Public releases use [SemVer](https://semver.org/) tags such as `v0.1.0`. |
| API implementation and controller | Builds from `main` are identified by their source commit and image digests. |
| HTTP API | The URL prefix, currently `/v1`, identifies the CLI–server protocol. Breaking changes require a new protocol version. |
| App manifest | The `version` field, currently `1`, identifies the format of `kosm.toml` or `app.toml`. |

## Releasing the CLI

On a clean, up-to-date `main`, run `just release-patch`, `just release-minor`,
or `just release-major`. Confirm the proposed tag and commit list. For the
first release, `just release-minor` creates `v0.1.0`.

After the tag passes Quality Graph, GitHub Actions creates a draft with CLI
binaries for Linux, macOS, and Windows, a source archive, and `SHA256SUMS`.
Review the draft and publish it when ready. Notes list platform changes
oldest first and use PR titles where available.

Optional Actions variables `LITELLM_BASE_URL` and `LITELLM_MODEL`, together
with the `LITELLM_API_KEY` secret, refine the release notes.

## License

[Apache License 2.0](LICENSE).
