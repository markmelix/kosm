package main

import (
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestCustomDomains(t *testing.T) {
	t.Parallel()

	for _, domain := range []string{"example.org", "example.co.uk", "example.ru"} {
		if !validCustomDomain(domain) {
			t.Errorf("expected a registered root domain: %s", domain)
		}
	}

	for _, domain := range []string{
		"co.uk", "localhost", "127.0.0.1", "alchemmist.xyz", "www.alchemmist.xyz",
		"*.example.org", "api.example.org", "example.org.", "https://example.org",
	} {
		if validCustomDomain(domain) {
			t.Errorf("accepted an unsupported domain: %s", domain)
		}
	}
}

func TestDomainBindingScope(t *testing.T) {
	t.Parallel()

	owner := api.DomainClaim{
		Domain: "example.org", Service: "example", Subject: "owner", Token: "",
	}
	other := owner
	other.Subject = "other"

	if !sameDomainOwner(owner, owner) || sameDomainOwner(owner, other) {
		t.Fatal("binding must be scoped to its requesting identity")
	}

	if api.DomainKey("pending", owner.Domain, owner.Subject, owner.Service) ==
		api.DomainKey("pending", other.Domain, other.Subject, other.Service) {
		t.Fatal("pending challenges must have separate storage keys")
	}

	other = owner
	other.Service = "different"
	if sameDomainOwner(owner, other) {
		t.Fatal("binding must be scoped to the requested service")
	}
}
