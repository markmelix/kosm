## Git-backed releases

Run `kosm deploy` in a clean GitHub checkout with a pushed upstream branch
and a committed `kosm.toml` and `Dockerfile` in the project directory.
Use `kosm deploy --commit <sha>` to deploy a particular full SHA reachable
from that branch. The worktree can include ignored files. Builds use the
content fetched by the API from GitHub at the requested SHA.

`kosm build` builds the same source and prints its image digest without
deploying it. Kosm records the image against the repository, project
directory, service name and SHA in Kubernetes. Deploying that source reuses
the recorded image. The API accepts Git source for new deploys and past
successful releases for rollback.

### Connect a private repository

Public GitHub projects can be fetched anonymously. For private projects,
install the platform's GitHub App on the selected repositories with Contents
read permission. Ask the platform operator to associate the installation and
permitted Kosm identities with each repository. The API exchanges its App
credential for a short-lived installation token scoped to the requested
repository and read-only contents.

Set `KOSM_GITHUB_APP_SLUG` to include an installation link in access errors.
Use `KOSM_GITHUB_APP_ID`, `KOSM_GITHUB_APP_KEY_FILE` and
`KOSM_GITHUB_REPOSITORIES` on the API. The last variable is a JSON object
keyed by lowercase `owner/repository`. Each entry contains an
`installationId` and a list of `subjects`, where each identity is the
current Kosm OIDC issuer, a newline, and the subject from that issuer.

The first version supports GitHub archives with regular files and
directories, with a 32 MiB archive limit. Repositories using submodules
must vendor their build inputs. Builds keep their existing BuildKit cache
policy.

### Inspect and roll back

`kosm status` shows the current source alongside its image. In `kosm dash`,
select a service and press `h` to see its most recent 30 completed rollouts.
Use the arrow keys to select a successful release, then press Enter and
confirm to roll back. In the CLI, `kosm rollback` selects the preceding
successful rollout, and `kosm rollback --commit <sha>` selects the newest
successful release for that commit.

Rollback reuses the saved digest and keeps the current domain and database
binding. It can restore a commit whose branch has been deleted as long as
Harbor still has the image. Keep Harbor retention aligned with the rollback
window. Release history belongs to the service and is removed when that
service is destroyed. Build records and image retention are managed
independently.
