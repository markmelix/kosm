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
In the Homelab overlay, point the Kosm resource URL at
`//install-remote?ref=<source-commit>` and pin both image digests using
Kustomize's `images` entries. Keep `kosm-harbor-pull` available in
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
