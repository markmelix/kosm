package platform

import (
	"strings"
	"testing"
)

func TestExternalOIDCClient(t *testing.T) {
	t.Parallel()

	var argo argoSettings
	argo.OIDC.ClientID = "existing-argo"
	argo.OIDC.defaultAuthentik()

	var component module
	component.Argo = &argo

	var config stack
	config.Modules = []module{component}

	if compileIntegrations(config).ArgoOIDCClientID != argo.OIDC.ClientID {
		t.Fatal("managed OIDC client missing by default")
	}

	argo.OIDC.ExternalClient = true
	plan := compileIntegrations(config)
	if plan.ArgoOIDCClientID != "" || !plan.ArgoRequiresRedis {
		t.Fatal("external client should omit provider reconciliation, not Redis")
	}

	rendered, err := argo.OIDC.config("https://identity.example.org")
	if err != nil || !strings.Contains(rendered, "existing-argo") || !strings.Contains(rendered, "$oidc.authentik.clientSecret") {
		t.Fatalf("missing OIDC configuration: %v", err)
	}

	if err = reconcileAuthentikLink(t.Context(), config); err != nil {
		t.Fatal(err)
	}

	argo.OIDC.ClientID = ""
	argo.OIDC.defaultAuthentik()

	if _, err = argo.OIDC.config("https://identity.example.org"); err == nil {
		t.Fatal("accepted an implicit external client ID")
	}
}
