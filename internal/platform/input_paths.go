package platform

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"gopkg.in/yaml.v3"
)

func compilerInputs(root string, config stack, runtime string) ([]string, error) {
	inputs := map[string]bool{manifestFile: true}
	for _, component := range config.Modules {
		err := addModuleInputs(root, component, inputs)
		if err != nil {
			return nil, err
		}
	}

	if runtime != "" {
		err := addOverlayInputs(root, runtime, inputs)
		if err != nil {
			return nil, err
		}
	}

	return slices.Sorted(maps.Keys(inputs)), nil
}

func addModuleInputs(root string, component module, inputs map[string]bool) error {
	if component.Source.Repository != "" {
		return nil
	}

	if component.Chart != "" {
		addInput(inputs, component.Chart)
		addInput(inputs, component.Values)
		for _, name := range component.ValuesFiles {
			addInput(inputs, name)
		}
	}

	if component.Manifest != "" {
		path := component.Manifest
		if component.Glob {
			path = filepath.Dir(path)
		}

		addInput(inputs, path)
	}

	if component.Identity != nil {
		for _, blueprint := range component.Identity.Extensions.Blueprints {
			addInput(inputs, blueprint.File)
		}

		for _, asset := range component.Identity.Extensions.MountedFiles {
			addInput(inputs, asset.File)
		}
	}

	if component.Path != "" {
		return addOverlayInputs(root, component.Path, inputs)
	}

	return nil
}

func addInput(inputs map[string]bool, path string) {
	if path != "" {
		inputs[filepath.Clean(path)] = true
	}
}

func addOverlayInputs(root, path string, inputs map[string]bool) error {
	path = filepath.Clean(path)
	if inputs[path] {
		return nil
	}

	if !filepath.IsLocal(path) {
		return errCheckoutPath
	}

	addInput(inputs, path)

	data, err := readOverlaySpec(root, path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	var sources struct {
		Resources  []string `yaml:"resources"`
		Bases      []string `yaml:"bases"`
		Components []string `yaml:"components"`
	}

	err = yaml.Unmarshal(data, &sources)
	if err != nil {
		return fmt.Errorf("decode overlay inputs: %w", err)
	}

	for _, refs := range [][]string{sources.Resources, sources.Bases, sources.Components} {
		for _, ref := range refs {
			err := addOverlayInputs(root, filepath.Join(path, ref), inputs)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func readOverlaySpec(root, path string) ([]byte, error) {
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open compiler input directory: %w", err)
	}

	defer func() { _ = files.Close() }()

	for _, name := range []string{"kustomization.yaml", "kustomization.yml", "Kustomization"} {
		data, err := files.ReadFile(filepath.Join(path, name))
		if err == nil {
			return data, nil
		}

		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return nil, fmt.Errorf("read overlay inputs: %w", err)
		}
	}

	return nil, os.ErrNotExist
}
