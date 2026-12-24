package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/BurntSushi/toml"
	"github.com/markmelix/kosm/internal/api"
	appmanifest "github.com/markmelix/kosm/internal/manifest"
)

const manifestFile = "kosm.toml"

var (
	errUnknownField  = errors.New("unsupported stack field")
	errInvalidModule = errors.New(
		"expected a unique module name and a built-in module, local Kustomize path, or local Helm chart and namespace",
	)
	errInvalidImage = errors.New("expected an immutable OCI image for this service")
	errInvalidPort  = errors.New("port must be between 1 and 65535")
	errImagePrefix  = errors.New("KOSM_STACK_IMAGE_PREFIX is required for stacks with services")
	imageRef        = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[a-f0-9]{64}$`)
)

type stack struct {
	Services map[string]service `toml:"services"`
	Modules  []module           `toml:"modules"`
}

type module struct {
	Name           string `toml:"name"`
	Path           string `toml:"path"`
	Chart          string `toml:"chart"`
	Namespace      string `toml:"namespace"`
	Values         string `toml:"values"`
	ForceConflicts bool   `toml:"force_conflicts"`
}

type service struct {
	Image string `json:"image" toml:"image"`
	Port  int    `json:"port"  toml:"port"`
}

func readStack(file, imagePrefix string) (stack, error) {
	var stack stack

	metadata, err := toml.DecodeFile(file, &stack)
	if err != nil {
		return stack, fmt.Errorf("decode stack: %w", err)
	}

	if key := appmanifest.UnsupportedField(metadata); key != nil {
		return stack, fmt.Errorf("%w: %s", errUnknownField, key)
	}

	err = validateModules(stack.Modules)
	if err != nil {
		return stack, err
	}

	return stack, validateServices(stack.Services, imagePrefix)
}

func validateModules(modules []module) error {
	names := make([]string, 0, len(modules))

	for _, module := range modules {
		if !api.ValidName(module.Name) || slices.Contains(names, module.Name) ||
			!module.validSource() {
			return fmt.Errorf("module %q: %w", module.Name, errInvalidModule)
		}

		names = append(names, module.Name)
	}

	return nil
}

func (m module) validSource() bool {
	if m.Chart != "" {
		return m.Path == "" && m.Namespace != "" && filepath.IsLocal(m.Chart) &&
			filepath.Clean(m.Chart) != "." && (m.Values == "" || filepath.IsLocal(m.Values))
	}

	if m.Path == "" {
		return m.Namespace == "" && m.Values == "" && isBuiltin(m.Name)
	}

	return m.Namespace == "" && m.Values == "" && filepath.IsLocal(m.Path) &&
		filepath.Clean(m.Path) != "."
}

func validateServices(services map[string]service, imagePrefix string) error {
	for name, service := range services {
		if !api.ValidName(name) || len(service.Image) > 255 ||
			!imageRef.MatchString(service.Image) ||
			(imagePrefix != "" && !api.ValidImage(service.Image, imagePrefix, name)) {
			return fmt.Errorf("service %q: %w", name, errInvalidImage)
		}

		if service.Port < 1 || service.Port > 65535 {
			return fmt.Errorf("service %q: %w", name, errInvalidPort)
		}
	}

	return nil
}
