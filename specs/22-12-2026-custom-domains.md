## Custom domains

Set `domain` under `[service]` before the first deployment of a service with
a newly registered root domain. Run `kosm deploy`
and add the TXT record printed by Kosm at the current DNS provider. Kosm waits for proof of control. Once it prints the Socrat nameservers, set
them at the registrar. The TXT record can then be removed from the old DNS
provider. The deploy continues when the new delegation is visible. If it
times out while waiting for DNS, run `kosm deploy` again to resume.

Kosm persists the binding to the authenticated identity and the service.
The binding survives service deletion. Redeploys and rollbacks keep the
domain. To transfer or release a binding, contact the platform operator.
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
