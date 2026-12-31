package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ServiceResourceForTest(name, image, namespace string, port int) ([]byte, error) {
	resources, err := appendServices(
		nil,
		map[string]service{name: {Enabled: nil, Image: image, Port: port}},
		namespace,
	)
	if err != nil {
		return nil, err
	}

	return resources[0].data, nil
}

func CheckoutPathForTest(root, path string) (string, error) {
	return checkoutPath(root, path)
}

func VerifyPinnedChartForTest(ctx context.Context, t *testing.T, fixture string) {
	t.Helper()

	var settings argoSettings
	settings.ChartVersion = "10.20.14"
	settings.ChartSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(settings.ChartVersion)))

	var argo module
	argo.Argo = &settings

	before, err := renderArgo(ctx, argo, true)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(fixture, "index"), []byte("10.21.0"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	after, err := renderArgo(ctx, argo, true)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("expected the pinned chart output after adding a new release: %v", err)
	}

	settings.ChartSHA256 = strings.Repeat("0", 64)
	_, err = renderArgo(ctx, argo, true)
	if !errors.Is(err, errChartArchiveDigest) {
		t.Fatalf("expected archive digest rejection, got %v", err)
	}
}

func MakeExecutableForTest(t *testing.T, root, filename string) {
	t.Helper()

	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()

	file, err := dir.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()

	err = file.Chmod(0o700)
	if err != nil {
		t.Fatal(err)
	}
}

func ExternalChartValuesForTest(dir, namespace string) (string, any, error) {
	var parent module
	parent.Name = "attached"
	parent.Namespace = namespace
	parent.Source.Declaration = "kosm.toml"
	parent.Source.Component = "site"

	resolved, err := externalChartModule(dir, parent)
	if err != nil {
		return "", nil, err
	}

	return resolved.Name, resolved.ChartSettings["replicas"], nil
}

func LockedRedisPreflightForTest(ctx context.Context, adopt bool) error {
	if adopt {
		return preflightLockedRedis(ctx, adoptMode)
	}

	return preflightLockedRedis(ctx, syncMode)
}

func VerifyLockedChartsForTest(t *testing.T, root string) {
	t.Helper()

	filename := filepath.Join(root, LockName)
	var config stack
	var argo, identity, harbor module
	argo.Name = argoCD
	argo.Argo = &argoSettings{}
	argo.Argo.ChartVersion = "10.20.14"
	identity.Name = authentikComponent
	identity.Identity = &authentikSettings{}
	identity.Identity.Version = "2026.8.6"
	harbor.Name = "harbor"
	config.Modules = []module{argo, identity, harbor}

	initial := fixtureChartResolutions(t, &config, filename)
	var plan lockedPlan
	plan.SchemaVersion = lockSchema
	plan.Charts = initial
	plan.Objects = []lockedObject{
		{
			Identity:       "core/ConfigMap/argocd/fixture",
			Component:      argoCD,
			Namespace:      argoNamespace,
			WaitForArgoAPI: false,
			Object:         planObject{},
		},
	}
	err := saveLock(filename, plan, false)
	if err != nil {
		t.Fatal(err)
	}

	writeChartFixture(t, root, "index", "99.0.0")
	config.Modules[2].ChartSettings = map[string]any{"memory": "8Gi"}
	after := fixtureChartResolutions(t, &config, filename)
	if len(after) != 2 || after[argoCD] != initial[argoCD] ||
		after[authentikComponent] != initial[authentikComponent] {
		t.Fatalf("expected unchanged Argo CD and Authentik resolutions: %v", after)
	}

	writeChartFixture(t, root, "authentik-2026.8.6.tgz", "replacement archive bytes")
	_, _, err = resolveCharts(t.Context(), &config, filename)
	if !errors.Is(err, errChartArchiveDigest) ||
		!strings.Contains(err.Error(), initial[authentikComponent].SHA256) {
		t.Fatalf("expected locked digest rejection, got %v", err)
	}
}

func fixtureChartResolutions(
	t *testing.T,
	config *stack,
	filename string,
) map[string]chartResolution {
	t.Helper()

	resolutions, cleanup, err := resolveCharts(t.Context(), config, filename)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(cleanup)

	return resolutions
}

func writeChartFixture(t *testing.T, root, filename, content string) {
	t.Helper()

	err := os.WriteFile(filepath.Join(root, filename), []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func VerifyExternalOIDCClient(t *testing.T) {
	t.Helper()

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
	if err != nil || !strings.Contains(rendered, "existing-argo") ||
		!strings.Contains(rendered, "$oidc.authentik.clientSecret") {
		t.Fatalf("missing OIDC configuration: %v", err)
	}

	err = reconcileAuthentikLink(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}

	argo.OIDC.ClientID = ""
	argo.OIDC.defaultAuthentik()

	_, err = argo.OIDC.config("https://identity.example.org")
	if err == nil {
		t.Fatal("accepted an implicit external client ID")
	}
}
