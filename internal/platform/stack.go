package platform

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/BurntSushi/toml"
	"github.com/markmelix/kosm/internal/api"
)

const manifestFile = "kosm.toml"

var (
	errUnknownField  = errors.New("unsupported stack field")
	errInvalidModule = errors.New(
		"expected a local manifest source, Kustomize path, or Helm chart and namespace",
	)
	errInvalidImage = errors.New("expected an immutable OCI image for this service")
	errInvalidPort  = errors.New("port must be between 1 and 65535")
	errImagePrefix  = errors.New("KOSM_STACK_IMAGE_PREFIX is required for stacks with services")
	helmReleaseName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,51}[a-z0-9])?$`)
	imageRef        = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[a-f0-9]{64}$`)
)

type stack struct {
	Images      map[string]imageDefinition
	Workloads   map[string]namedWorkload
	Defaults    stackDefaults
	Connections map[string]databaseConnection
	Services    map[string]service
	Modules     []module
}

type module struct {
	ArtifactBindings map[string]string  `toml:"artifact_bindings"`
	ChartArchive     string             `toml:"-"`
	Instance         string             `toml:"-"`
	Name             string             `toml:"-"`
	Enabled          *bool              `toml:"enabled"`
	Path             string             `toml:"path"`
	Manifest         string             `toml:"manifest"`
	Chart            string             `toml:"chart"`
	Namespace        string             `toml:"namespace"`
	Values           string             `toml:"values"`
	ArgoValues       map[string]any     `toml:"-"`
	Argo             *argoSettings      `toml:"-"`
	URL              string             `toml:"url"`
	ValuesFiles      []string           `toml:"values_files"`
	SkipHooks        bool               `toml:"skip_hooks"`
	Identity         *authentikSettings `toml:"-"`
	Glob             bool               `toml:"-"`
	Source           chartSource        `toml:"source"`
	InlineSettings   bool               `toml:"-"`
	ChartSettings    map[string]any     `toml:"settings"`
}

type service struct {
	Enabled *bool  `json:"-"     toml:"enabled"`
	Image   string `json:"image" toml:"image"`
	Port    int    `json:"port"  toml:"port"`
}

func readStack(file, imagePrefix string) (stack, error) {
	var tables map[string]toml.Primitive

	metadata, err := toml.DecodeFile(file, &tables)
	if err != nil {
		return stack{}, fmt.Errorf("decode stack: %w", err)
	}

	config, err := decodeStack(&metadata, tables)
	if err != nil {
		return config, err
	}

	err = validateStackFields(metadata, config.Modules)
	if err != nil {
		return config, err
	}

	err = config.linkArgo()
	if err != nil {
		return config, err
	}

	return config, validateServices(config.Services, imagePrefix)
}

func validateStackFields(metadata toml.MetaData, modules []module) error {
	for _, key := range metadata.Undecoded() {
		if len(key) == 4 && key[0] == workloadsKey && key[2] == "image" && key[3] == "from" {
			continue
		}
		if len(key) == 1 && key[0] == "version" {
			continue
		}

		if len(key) > 2 && key[1] == "settings" &&
			slices.ContainsFunc(modules, func(module module) bool {
				return module.Instance == key[0] && module.InlineSettings
			}) {
			continue
		}

		return fmt.Errorf("%w: %s", errUnknownField, key)
	}

	return nil
}

func decodeStack(metadata *toml.MetaData, tables map[string]toml.Primitive) (stack, error) {
	var config stack
	config.Services = make(map[string]service)
	err := config.decodeSharedSettings(metadata, tables)
	if err != nil {
		return config, err
	}

	for _, key := range metadata.Keys() {
		name := key[0]
		table, pending := tables[name]
		if !pending || name == "version" {
			continue
		}

		delete(tables, name)

		err := config.decodeComponent(metadata, name, table)
		if err != nil {
			return config, fmt.Errorf("component %q: %w", name, err)
		}
	}

	return config, nil
}

func (s *stack) decodeSharedSettings(
	metadata *toml.MetaData,
	tables map[string]toml.Primitive,
) error {
	for name, target := range map[string]any{
		"defaults": &s.Defaults, "connections": &s.Connections, "images": &s.Images, workloadsKey: &s.Workloads,
	} {
		table, exists := tables[name]
		if !exists {
			continue
		}

		err := metadata.PrimitiveDecode(table, target)
		if err != nil {
			return fmt.Errorf("decode stack %s: %w", name, err)
		}

		delete(tables, name)
	}

	return nil
}

func (s *stack) decodeComponent(metadata *toml.MetaData, name string, table toml.Primitive) error {
	moduleType, err := componentType(metadata, name, table)
	if err != nil {
		return err
	}

	switch moduleType {
	case argoCD:
		return s.decodeArgo(metadata, name, table)
	case authentikComponent:
		return s.decodeAuthentik(metadata, name, table)
	case harborComponent, rancherComponent:
		return s.decodeNativeChart(metadata, name, moduleType, table)
	}

	if metadata.IsDefined(name, "image") || metadata.IsDefined(name, "port") {
		var service service

		err := metadata.PrimitiveDecode(table, &service)
		if err != nil {
			return fmt.Errorf("decode service: %w", err)
		}

		if service.Enabled == nil || *service.Enabled {
			s.Services[name] = service
		}

		return nil
	}

	var module module

	err = metadata.PrimitiveDecode(table, &module)
	if err != nil {
		return fmt.Errorf("decode module: %w", err)
	}

	module.Name = name
	module.Instance = name
	module.InlineSettings = module.ChartSettings != nil
	err = module.configureSource()
	if err != nil {
		return err
	}

	if module.Enabled == nil || *module.Enabled {
		s.Modules = append(s.Modules, module)
	}

	return nil
}

func componentType(metadata *toml.MetaData, name string, table toml.Primitive) (string, error) {
	var selector struct {
		Module string `toml:"module"`
	}

	err := metadata.PrimitiveDecode(table, &selector)
	if err != nil {
		return "", fmt.Errorf("decode module type: %w", err)
	}

	if selector.Module == "" {
		return name, nil
	}

	if !helmReleaseName.MatchString(name) || !slices.Contains(
		[]string{argoCD, authentikComponent, harborComponent, rancherComponent},
		selector.Module,
	) {
		return "", fmt.Errorf(
			"%w: module type %q or instance name %q",
			errInvalidModule,
			selector.Module,
			name,
		)
	}

	return selector.Module, nil
}

func (s *stack) checkSingleton(release string) error {
	for _, component := range s.Modules {
		if component.Name == release {
			return fmt.Errorf("%w: only one %s module is supported", errInvalidModule, release)
		}
	}

	return nil
}

func (m *module) validSource() bool {
	if m.Chart != "" || m.Source.Declaration != "" {
		return m.validChart()
	}

	if m.Source.Repository != "" || m.Source.Commit != "" || m.Namespace != "" || m.Values != "" ||
		len(m.ValuesFiles) != 0 ||
		m.SkipHooks {
		return false
	}

	if m.Manifest != "" {
		return m.Path == "" && filepath.IsLocal(m.Manifest) && filepath.Clean(m.Manifest) != "."
	}

	return filepath.IsLocal(m.Path) && filepath.Clean(m.Path) != "."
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

func (m *module) validChart() bool {
	if !helmReleaseName.MatchString(m.Name) || m.Path != "" ||
		m.Namespace == "" || m.Manifest != "" || !m.Source.valid() {
		return false
	}

	if m.Source.Declaration != "" {
		return m.Chart == "" && m.Values == "" && len(m.ValuesFiles) == 0 && !m.SkipHooks
	}

	return filepath.IsLocal(m.Chart) && filepath.Clean(m.Chart) != "." &&
		validValuesSources(m.Values, m.ValuesFiles)
}

func validValuesSources(single string, files []string) bool {
	if single != "" {
		return len(files) == 0 && filepath.IsLocal(single)
	}

	for _, file := range files {
		if !filepath.IsLocal(file) {
			return false
		}
	}

	return true
}
