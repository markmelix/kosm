# Set up authenticated remote deployment on Socrat

This overlay includes the existing controller and adds the HTTPS API at
`kosm.apps.socrat.alchemmist.xyz`. It serves one trusted sandbox. Every member
of `kosm-developers` can deploy code and read or remove any service in that
sandbox. Use a dedicated BuildKit worker for this trust group, outside the Socrat
cluster on a dedicated VM or build host. Dockerfiles execute code on that worker.
Use a private network, restrict inbound traffic to the API's egress addresses,
and allow build traffic only to the registries and package sources it needs.
The client and server authenticate each other with TLS. The BuildKit endpoint
has no public ingress.

## Configure Authentik

Create an OAuth2/OpenID provider and an application with slug `kosm`.

- Set the client type to **Public** and client ID to `kosm-cli`.
- Use the existing MFA authorization flow and authorize only the group
  `kosm-developers` on the application.
- Use authorization code flow with PKCE and a strict redirect URI of
  `http://127.0.0.1:43873/callback`.
- Select an RSA signing key and per-provider issuer mode. The expected issuer
  is `https://auth.socrat.alchemmist.xyz/application/o/kosm/`.
- Include an array named `groups` in signed tokens with the user's group names.
  Use an OAuth scope mapping for `profile` if the default mapping does not
  provide this claim, and enable inclusion of mapped claims in tokens.
- Give access tokens a short lifetime suitable for releases. The CLI asks the
  user to sign in again after expiry.

## Configure the builder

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

## Publish and roll out

Run **Publish controller** on Kosm `main` to publish the controller and API.
In the Homelab overlay, point the Kosm resource URL at
`//install-remote?ref=<source-commit>` and pin both image digests using
Kustomize's `images` entries. Keep `kosm-harbor-pull` available in
`kosm-test`. The existing wildcard DNS covers the API hostname.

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
