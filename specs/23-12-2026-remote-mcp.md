## Remote Kosm MCP

Add the Socrat MCP endpoint as a Streamable HTTP server in a compatible
client, then choose its OAuth sign-in action. In Codex CLI, use
`codex mcp add kosm --url <endpoint>` and `codex mcp login kosm`.
Authentik supplies the same user identity and developer access as
`kosm login`. The client manages its own OAuth session.

Use the list, service status, logs and release history tools to inspect Kosm.
`build` and `deploy` take a service name, GitHub repository, remote branch,
full commit SHA and optional project directory. Check `get_operation` for
the submitted build or deployment. Once the API accepts a deploy,
`get_service` reports its current rollout. Use `prepare_domain` to obtain
DNS instructions before deploying a manifest that changes its domain. Rollback
takes a release ID or commit. Deletion requires confirming the service name.

### Deployment

The Go service validates MCP tokens for its own resource URL. An OAuth
authorization server provides dynamic client registration and delegates
browser authentication to Authentik with PKCE. The MCP process presents its
registered resource credential and the caller's MCP token to the broker to
obtain the separate Authentik token already issued for the Kosm API. The
existing API enforces the user's permissions and checks domain and release
ownership using the existing Authentik issuer and subject.

The OAuth broker persists its sessions. Build and deploy operation IDs are
scoped to the initiating user and kept for one hour in the MCP process.
If the MCP process restarts during a request, check service status before
resubmitting the operation.
