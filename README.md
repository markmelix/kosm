## Kosm

Deploy a Dockerfile-based service to the Socrat cluster and get an HTTPS URL.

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
