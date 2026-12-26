package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os/exec"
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

	argo := module{
		Name: argoCD, Enabled: nil, Chart: "", Path: "", Manifest: "",
		Namespace: argoNamespace, Values: "", ArgoValues: nil, SkipHooks: false,
	}
	applications := make([]module, 0, len(fields))

	for _, name := range slices.Sorted(maps.Keys(fields)) {
		value := fields[name]

		switch name {
		case "enabled":
			err = metadata.PrimitiveDecode(value, &argo.Enabled)
		case "skip_hooks":
			err = metadata.PrimitiveDecode(value, &argo.SkipHooks)
		case "values":
			err = metadata.PrimitiveDecode(value, &argo.ArgoValues)
		default:
			applications, err = appendArgoApplication(metadata, name, value, applications)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	if argo.Enabled == nil || *argo.Enabled {
		s.Modules = append(s.Modules, argo)
		s.Modules = append(s.Modules, applications...)
	}

	return nil
}

func appendArgoApplication(
	metadata *toml.MetaData, name string, table toml.Primitive, applications []module,
) ([]module, error) {
	var app argoApplication

	err := metadata.PrimitiveDecode(table, &app)
	if err != nil {
		return nil, fmt.Errorf("decode Application: %w", err)
	}

	entry := module{
		Name: argoCD + "." + name, Enabled: app.Enabled, Chart: "", Path: "",
		Manifest: app.Manifest, Namespace: "", Values: "", ArgoValues: nil, SkipHooks: false,
	}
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

	if module.SkipHooks {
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
