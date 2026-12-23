## Custom domains

Set `domain` under `[service]` to attach a registered root domain to a new
or existing service. Run `kosm deploy`
and add the TXT record printed by Kosm at the current DNS provider. Kosm waits for proof of control. Once it prints the Socrat nameservers, set
them at the registrar. The TXT record can then be removed from the old DNS
provider. The deploy continues when the new delegation is visible. If it
times out while waiting for DNS, run `kosm deploy` again to resume.

Kosm persists the binding to the authenticated identity and the service.
The binding survives service deletion. An existing domain can be replaced by
setting the new domain in the manifest and deploying. The current binding owner
must verify the new domain. Kosm keeps the previous route while the new
certificate is issued, then removes the previous route and DNS binding.
Remove the domain field and redeploy to retire the custom address and keep
the generated Kosm URL. Rollbacks keep the current domain. Contact the platform operator to transfer
a binding to another identity.
The default Kosm URL remains routed. The attached domain is the primary
URL reported by status and deploy.

### Platform integration

The API enables custom domains when `KOSM_DOMAIN_NAMESERVERS` lists the
approved authority names. Socrat pulls `GET /v1/public-domains` to publish
zones from verified bindings. The list includes public hostnames only.
The controller creates a second Ingress with its own certificate using
the configured issuer. The first release supports newly registered domains
and assumes the operator has commissioned the DNS authorities and web
entrance.
