package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os/exec"
	"path"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
)

const (
	argoCD        = "argo-cd"
	argoNamespace = "argocd"
	argoRepo      = "https://argoproj.github.io/argo-helm"
)

type argoApplication struct {
	Enabled  *bool  `toml:"enabled"`
	Manifest string `toml:"manifest"`
}

func (s *stack) decodeArgo(metadata *toml.MetaData, table toml.Primitive) error {
	var fields map[string]toml.Primitive
	err := metadata.PrimitiveDecode(table, &fields)
	if err != nil {
		return fmt.Errorf("decode Argo CD: %w", err)
	}

	var argo module
	argo.Name = argoCD
	argo.Namespace = argoNamespace
	var settings argoSettings
	var appPattern string
	applications := make([]module, 0, len(fields))

	for _, name := range slices.Sorted(maps.Keys(fields)) {
		value := fields[name]
		switch name {
		case argoEnabledKey:
			err = metadata.PrimitiveDecode(value, &argo.Enabled)
		case "apps":
			err = metadata.PrimitiveDecode(value, &appPattern)
		default:
			applications, err = decodeArgoEntry(metadata, &settings, name, value, applications)
		}

		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	argo.Argo = &settings

	if appPattern != "" {
		source, err := argoApplicationGlob(appPattern, len(applications))
		if err != nil {
			return err
		}

		applications = append(applications, source)
	}

	if argo.Enabled == nil || *argo.Enabled {
		s.Modules = append(s.Modules, argo)
		s.Modules = append(s.Modules, applications...)
	}

	return nil
}

func argoApplicationGlob(pattern string, explicitApps int) (module, error) {
	_, err := path.Match(pattern, "")
	if err != nil || !filepath.IsLocal(pattern) || explicitApps != 0 {
		return module{}, fmt.Errorf(
			"%w: apps must be a local glob and cannot be mixed with Application tables",
			errInvalidModule,
		)
	}

	var source module
	source.Name = argoCD + ".apps"
	source.Manifest = pattern
	source.Glob = true

	return source, nil
}

func decodeArgoEntry(
	metadata *toml.MetaData, settings *argoSettings, name string,
	value toml.Primitive, applications []module,
) ([]module, error) {
	handled, err := decodeArgoSetting(metadata, settings, name, value)
	if err != nil || handled {
		return applications, err
	}

	return appendArgoApplication(metadata, name, value, applications)
}

func appendArgoApplication(
	metadata *toml.MetaData, name string, table toml.Primitive, applications []module,
) ([]module, error) {
	var app argoApplication

	err := metadata.PrimitiveDecode(table, &app)
	if err != nil {
		return nil, fmt.Errorf("decode Application: %w", err)
	}

	var entry module
	entry.Name = argoCD + "." + name
	entry.Enabled = app.Enabled
	entry.Manifest = app.Manifest
	if app.Manifest == "" || !entry.validSource() {
		return nil, errInvalidModule
	}

	if app.Enabled == nil || *app.Enabled {
		applications = append(applications, entry)
	}

	return applications, nil
}

func renderArgo(ctx context.Context, module module) ([]byte, error) {
	const namespaceManifest = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: argocd\n---\n"

	render := exec.CommandContext(ctx, "helm", "template", argoCD, argoCD,
		"--repo="+argoRepo, "--namespace="+argoNamespace, "--include-crds")

	var input []byte
	if module.ArgoValues != nil {
		var err error

		input, err = json.Marshal(module.ArgoValues)
		if err != nil {
			return nil, fmt.Errorf("encode Argo Helm values: %w", err)
		}

		render.Args = append(render.Args, "--values=-")
	}

	redis, err := command(exec.CommandContext(ctx, "kubectl", "--namespace="+argoNamespace,
		"get", "secret", "argocd-redis", "--ignore-not-found", "-o", "name"), nil)
	if err != nil {
		return nil, fmt.Errorf("check Argo Redis bootstrap: %w", err)
	}

	if len(redis) != 0 {
		render.Args = append(render.Args, "--no-hooks")
	}

	data, err := command(render, input)
	if err != nil {
		return nil, err
	}

	return append([]byte(namespaceManifest), data...), nil
}

func waitForArgoAPI(ctx context.Context) error {
	_, err := command(exec.CommandContext(ctx, "kubectl", "wait", "--for=condition=Established",
		"crd/applications.argoproj.io", "--timeout=60s"), nil)

	return err
}

func (s *stack) linkArgo() error {
	var authentikURL string
	for _, component := range s.Modules {
		if component.Name == authentikComponent {
			authentikURL = component.URL
		}
	}

	for index, component := range s.Modules {
		if component.Argo == nil {
			continue
		}

		if authentikURL != "" && component.Argo.Host != "" {
			component.Argo.OIDC.defaultAuthentik()
			if component.Argo.SessionDuration == "" {
				component.Argo.SessionDuration = "8h"
			}
		}

		values, err := component.Argo.helmValues(authentikURL)
		if err != nil {
			return err
		}

		s.Modules[index].ArgoValues = values
	}

	return nil
}
