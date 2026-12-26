package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
)

const (
	authentikComponent       = "authentik"
	authentikRepo            = "https://charts.goauthentik.io"
	defaultIdentityNamespace = "identity"
	authentikRuntime         = "authentik-runtime"
)

var (
	errAuthentikURL       = errors.New("authentik URL must be an HTTPS origin")
	errAuthentikBootstrap = errors.New("could not initialize Authentik namespace or credentials")
	errAuthentikExisting  = errors.New(
		"existing Authentik credentials require an explicit adoption profile",
	)
)

func (m *module) configureSource() error {
	if m.Name == authentikComponent {
		return m.configureAuthentik()
	}

	if m.URL != "" || !m.validSource() {
		return errInvalidModule
	}

	return nil
}

func (m *module) configureAuthentik() error {
	if m.URL != "" && !validAuthentikOrigin(m.URL) {
		return errAuthentikURL
	}

	if m.Namespace == "" {
		m.Namespace = defaultIdentityNamespace
	}

	if m.builtinAuthentik() {
		if m.Path != "" || m.Manifest != "" || m.Values != "" || len(m.ValuesFiles) != 0 ||
			m.SkipHooks {
			return errInvalidModule
		}

		return nil
	}

	if !m.validChart() {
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
	return m.Name == authentikComponent && m.Chart == ""
}

func prepareAuthentik(ctx context.Context, stack stack) error {
	for _, m := range stack.Modules {
		if m.builtinAuthentik() {
			return initializeAuthentik(ctx, m.Namespace)
		}
	}

	return nil
}

func initializeAuthentik(ctx context.Context, namespace string) error {
	manifest := map[string]any{
		apiVersionKey: "v1", kindKey: "Namespace",
		metadataKey: map[string]string{argoNameKey: namespace},
	}
	input, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode Authentik namespace: %w", err)
	}

	_, err = command(exec.CommandContext(ctx, "kubectl", "apply", "--server-side",
		"--field-manager="+fieldManager, "-f", "-"), input)
	if err != nil {
		return err
	}

	return ensureAuthentikCredentials(ctx, namespace)
}

func ensureAuthentikCredentials(ctx context.Context, namespace string) error {
	get := exec.CommandContext(ctx, "kubectl")
	get.Args = append(
		get.Args,
		"-n",
		namespace,
		"get",
		"secret",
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
			argoNameKey: authentikRuntime, "namespace": namespace,
			"labels": map[string]string{"platform.kosm.io/bootstrap": authentikComponent},
		},
		"type": "Opaque",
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

func renderAuthentik(ctx context.Context, component module) ([]byte, error) {
	values := map[string]any{
		authentikComponent: map[string]any{
			"existingSecret": map[string]string{"secretName": authentikRuntime},
			"postgresql": map[string]string{
				"host": "authentik-postgresql",
				"user": authentikComponent,
				"name": authentikComponent,
			},
		},
		"postgresql": map[string]any{
			"enabled": true,
			"auth": map[string]string{
				"existingSecret": authentikRuntime,
				"username":       "authentik",
				"database":       "authentik",
			},
		},
	}
	if component.URL != "" {
		endpoint, _ := url.Parse(component.URL)
		values["server"] = map[string]any{
			"ingress": map[string]any{"enabled": true, "hosts": []string{endpoint.Hostname()}},
		}
	}

	input, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode Authentik chart values: %w", err)
	}

	render := exec.CommandContext(ctx, "helm")
	render.Args = append(render.Args, "template", authentikComponent, authentikComponent,
		"--repo="+authentikRepo, "--namespace="+component.Namespace, "--values=-")

	return command(render, input)
}
