package platform

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
)

const (
	authentikComponent       = "authentik"
	authentikRepo            = "https://charts.goauthentik.io"
	defaultIdentityNamespace = "identity"
	authentikRuntime         = "authentik-runtime"
)

var (
	errAuthentikPin = errors.New(
		"authentik requires a pinned chart version and archive digest",
	)
	authentikChartVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	errAuthentikURL       = errors.New("authentik URL must be an HTTPS origin")
	errAuthentikBootstrap = errors.New("could not initialize Authentik namespace or credentials")
	errAuthentikExisting  = errors.New(
		"existing Authentik credentials require an explicit adoption profile",
	)
)

func (m *module) configureSource() error {
	if m.URL != "" || !m.validSource() {
		return errInvalidModule
	}

	return nil
}

func validAuthentikOrigin(raw string) bool {
	endpoint, err := url.Parse(raw)

	return err == nil && endpoint.Scheme == httpsScheme && endpoint.Hostname() != "" &&
		endpoint.User == nil && (endpoint.Path == "" || endpoint.Path == "/") &&
		endpoint.RawQuery == "" && endpoint.Fragment == ""
}

func (m *module) builtinAuthentik() bool {
	return m.Identity != nil
}

func prepareAuthentik(ctx context.Context, stack stack) error {
	for _, m := range stack.Modules {
		if m.builtinAuthentik() && m.Identity.Database.Host == "" {
			return initializeAuthentik(ctx, m.Namespace)
		}
	}

	return nil
}

func initializeAuthentik(ctx context.Context, namespace string) error {
	err := ensureIntegrationNamespace(ctx, namespace)
	if err != nil {
		return err
	}

	return ensureAuthentikCredentials(ctx, namespace)
}

func ensureIntegrationNamespace(ctx context.Context, namespace string) error {
	manifest := map[string]any{
		apiVersionKey: "v1", kindKey: "Namespace",
		metadataKey: map[string]string{argoNameKey: namespace},
	}
	input, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode integration namespace: %w", err)
	}

	_, err = command(exec.CommandContext(ctx, "kubectl", "apply", "--server-side",
		"--field-manager="+fieldManager, "-f", "-"), input)
	if err != nil {
		return err
	}

	return nil
}

func ensureAuthentikCredentials(ctx context.Context, namespace string) error {
	get := exec.CommandContext(ctx, "kubectl")
	get.Args = append(
		get.Args,
		"-n",
		namespace,
		"get",
		secretKey,
		authentikRuntime,
		"--ignore-not-found",
		"-o=jsonpath={.metadata.name}/{.metadata.labels.platform\\.kosm\\.io/bootstrap}",
	)

	existing, err := command(get, nil)
	if err != nil {
		return errAuthentikBootstrap
	}

	if len(existing) != 0 {
		if string(existing) != authentikRuntime+"/authentik" {
			return errAuthentikExisting
		}

		return nil
	}

	password := rand.Text()
	secret := map[string]any{
		apiVersionKey: "v1", kindKey: "Secret",
		metadataKey: map[string]any{
			argoNameKey: authentikRuntime, namespaceKey: namespace,
			labelsKey: map[string]string{"platform.kosm.io/bootstrap": authentikComponent},
		},
		typeKey: "Opaque",
		"stringData": map[string]string{
			"AUTHENTIK_SECRET_KEY":           rand.Text() + rand.Text(),
			"AUTHENTIK_BOOTSTRAP_PASSWORD":   rand.Text(),
			"AUTHENTIK_BOOTSTRAP_TOKEN":      rand.Text() + rand.Text(),
			"AUTHENTIK_POSTGRESQL__PASSWORD": password,
			"postgres-password":              rand.Text(),
			"password":                       password,
		},
	}
	input, err := json.Marshal(secret)
	if err != nil {
		return errAuthentikBootstrap
	}

	_, err = secureKubectl(ctx, input, "create", "-f", "-", "-o", "name")
	if err != nil {
		return errAuthentikBootstrap
	}

	return nil
}

func renderAuthentik(
	ctx context.Context,
	dir string,
	component module,
	offline bool,
) ([]byte, error) {
	values, err := authentikValues(dir, component)
	if err != nil {
		return nil, err
	}

	input, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode Authentik chart values: %w", err)
	}

	render := exec.CommandContext(ctx, "helm")
	render.Args = append(render.Args, "template", authentikComponent, authentikComponent,
		"--namespace="+component.Namespace, "--values=-")

	chart := component.Identity
	switch {
	case component.ChartArchive != "":
		render.Args[3] = component.ChartArchive
	case chart.ChartSHA256 != "" || offline:
		dir, err := os.MkdirTemp("", "kosm-authentik-chart-")
		if err != nil {
			return nil, fmt.Errorf("create authentik chart directory: %w", err)
		}

		defer func() { _ = os.RemoveAll(dir) }()

		archive, err := pinnedAuthentikChart(ctx, dir, chart)
		if err != nil {
			return nil, err
		}

		render.Args[3] = archive
	default:
		render.Args = append(render.Args, "--repo="+authentikRepo)
		if chart.Version != "" {
			render.Args = append(render.Args, "--version="+chart.Version)
		}
	}

	data, err := command(render, input)
	if err != nil {
		return nil, err
	}

	if component.Identity.Database.Host != "" {
		return preserveAuthentikPolicy(ctx, data, component.Identity)
	}

	return data, nil
}

func authentikValues(dir string, component module) (map[string]any, error) {
	if component.Identity.Database.Host != "" {
		return component.Identity.existingValues(dir)
	}

	values := map[string]any{
		authentikComponent: map[string]any{
			existingSecretKey: map[string]string{secretNameKey: authentikRuntime},
			postgresqlKey: map[string]string{
				hostKey:     "authentik-postgresql",
				"user":      authentikComponent,
				argoNameKey: authentikComponent,
			},
		},
		postgresqlKey: map[string]any{
			argoEnabledKey: true,
			"auth": map[string]string{
				existingSecretKey: authentikRuntime,
				"username":        "authentik",
				"database":        "authentik",
			},
		},
	}
	if component.URL != "" {
		endpoint, _ := url.Parse(component.URL)
		values[serverKey] = map[string]any{
			ingressKey: map[string]any{
				argoEnabledKey: true,
				hostsKey:       []string{endpoint.Hostname()},
			},
		}
	}

	return values, nil
}

func pinnedAuthentikChart(
	ctx context.Context,
	dir string,
	settings *authentikSettings,
) (string, error) {
	if !authentikChartVersion.MatchString(settings.Version) ||
		!argoChartDigest.MatchString(settings.ChartSHA256) {
		return "", errAuthentikPin
	}

	return pullPinnedChart(
		ctx,
		dir,
		authentikComponent,
		authentikRepo,
		settings.Version,
		settings.ChartSHA256,
	)
}
