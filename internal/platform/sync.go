package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/markmelix/kosm/internal/api"
)

const (
	fieldManager  = "kosm-platform"
	httpsScheme   = "https"
	apiVersionKey = "apiVersion"
	kindKey       = "kind"
	metadataKey   = "metadata"
	valueKey      = "value"
)

var (
	errSource = errors.New(
		"stack repository must be a public HTTPS Git URL and a branch is required",
	)
	errNamespace     = errors.New("KOSM_STACK_NAMESPACE is required for stacks with services")
	errStackRevision = errors.New("unexpected stack Git revision")
	errCheckoutPath  = errors.New("path resolves outside the Git checkout")
)

type settings struct {
	repository       string
	branch           string
	namespace        string
	imagePrefix      string
	runtimePath      string
	expectedRevision string
	offline          bool
	requireLock      bool
	adoptionPlan     string
}

type manifest struct {
	name           string
	namespace      string
	data           []byte
	waitForArgoAPI bool
}

func syncStack(ctx context.Context, config settings, mode applyMode) error {
	err := config.validateSource()
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "kosm-stack-")
	if err != nil {
		return fmt.Errorf("create checkout directory: %w", err)
	}

	defer func() { _ = os.RemoveAll(dir) }()

	revision, err := checkout(ctx, config, dir)
	if err != nil {
		return err
	}

	log.Printf("Reconciling stack at %s", revision)

	filename := filepath.Join(dir, LockName)
	_, err = os.Stat(filename)
	if err == nil {
		return syncLockedStack(ctx, config, filename, revision, mode)
	}

	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check stack lock: %w", err)
	}

	if config.requireLock {
		return fmt.Errorf("required stack lock: %w", err)
	}

	stack, err := loadStack(config, dir)
	if err != nil {
		return err
	}

	return reconcileStack(ctx, config, stack, dir, revision, mode)
}

func syncLockedStack(
	ctx context.Context,
	config settings,
	filename, revision string,
	mode applyMode,
) error {
	scope := LockScope{Namespace: "", Platform: true}
	plan, entries, err := lockedManifests(filename, scope)
	if err != nil {
		return err
	}

	if plan.RuntimePath != config.runtimePath {
		return errStaleLock
	}

	err = reconcileLock(ctx, plan, entries, config, scope, mode)
	if err != nil {
		return err
	}

	logStackResult(revision, mode)

	return nil
}

func logStackResult(revision string, mode applyMode) {
	if mode.dryRun() {
		log.Printf("Server dry run passed for stack at %s", revision)
	} else {
		log.Printf("Applied stack at %s", revision)
	}
}

func reconcileStack(
	ctx context.Context,
	config settings,
	stack stack,
	dir, revision string,
	mode applyMode,
) error {
	err := adoptArgoClientID(ctx, &stack)
	if err != nil {
		return err
	}

	manifests, err := renderStack(ctx, config, stack, dir)
	if err != nil {
		return err
	}

	err = verifyAdoptionPlan(config, manifests, mode)
	if err != nil {
		return err
	}

	if !mode.dryRun() {
		err = prepareAuthentik(ctx, stack)
		if err != nil {
			return err
		}
	}

	err = applyStack(ctx, manifests, mode)
	if err != nil {
		return err
	}

	if mode.dryRun() {
		log.Printf("Server dry run passed for stack at %s", revision)

		return nil
	}

	err = reconcileAuthentikLink(ctx, stack)
	if err != nil {
		return err
	}

	log.Printf("Applied stack at %s", revision)

	return nil
}

func verifyAdoptionPlan(config settings, manifests []manifest, mode applyMode) error {
	if !mode.force() {
		return nil
	}

	fingerprint, err := adoptionFingerprint(manifests)
	if err != nil {
		return err
	}

	if mode == adoptMode && (config.expectedRevision == "" || fingerprint != config.adoptionPlan) {
		return errAdoptionPlan
	}

	log.Printf("Adoption plan SHA256 %s", fingerprint)

	return nil
}

func (config settings) validateSource() error {
	repository, err := url.Parse(config.repository)
	if err != nil || repository.Scheme != httpsScheme || repository.Hostname() == "" ||
		repository.User != nil || repository.RawQuery != "" || repository.Fragment != "" ||
		config.branch == "" {
		return errSource
	}

	return nil
}

func checkout(ctx context.Context, config settings, dir string) (string, error) {
	clone := exec.CommandContext(ctx, "git")
	clone.Args = append(clone.Args, "clone", "--quiet", "--depth=1", "--no-tags",
		"--single-branch", "--branch="+config.branch, "--", config.repository, dir)

	_, err := command(clone, nil)
	if err != nil {
		return "", err
	}

	head := exec.CommandContext(ctx, "git")
	head.Dir = dir
	head.Args = append(head.Args, "rev-parse", "HEAD")

	revision, err := command(head, nil)
	if err != nil {
		return "", err
	}

	actual := strings.TrimSpace(string(revision))
	if config.expectedRevision != "" && actual != config.expectedRevision {
		return "", fmt.Errorf(
			"%w: expected %s, got %s",
			errStackRevision,
			config.expectedRevision,
			actual,
		)
	}

	return actual, nil
}

func loadStack(config settings, dir string) (stack, error) {
	file, err := checkoutPath(dir, manifestFile)
	if err != nil {
		return stack{}, err
	}

	result, err := readStack(file, config.imagePrefix)
	if err != nil {
		return stack{}, err
	}

	err = validateTarget(config, result)
	if err != nil {
		return stack{}, err
	}

	return result, nil
}

func renderStack(
	ctx context.Context,
	config settings,
	stack stack,
	dir string,
) ([]manifest, error) {
	if config.runtimePath != "" {
		if !filepath.IsLocal(config.runtimePath) {
			return nil, errCheckoutPath
		}

		var runtime module
		runtime.Name = "kosm-runtime"
		runtime.Path = config.runtimePath
		stack.Modules = append(stack.Modules, runtime)
	}

	manifests := make([]manifest, 0, len(stack.Modules)+len(stack.Services))
	for _, module := range stack.Modules {
		data, err := renderModule(ctx, dir, module, config.offline)
		if err != nil {
			return nil, fmt.Errorf("render module %s: %w", module.Name, err)
		}

		instance := module.Instance
		if instance == "" {
			instance = module.Name
		}

		manifests = append(manifests, manifest{
			name:           instance,
			namespace:      module.Namespace,
			data:           data,
			waitForArgoAPI: module.Name == argoCD,
		})
	}

	if !config.offline && (len(stack.Images) != 0 || len(stack.Workloads) != 0) {
		return nil, errStaleLock
	}

	workloads, err := renderNamedWorkloads(stack.Workloads, config.namespace)
	if err != nil {
		return nil, err
	}

	return appendServices(append(manifests, workloads...), stack.Services, config.namespace)
}

func renderModule(ctx context.Context, dir string, module module, offline bool) ([]byte, error) {
	if module.builtinAuthentik() {
		return renderAuthentik(ctx, dir, module, offline)
	}

	if module.Name == argoCD {
		return renderArgo(ctx, module, offline)
	}

	if module.Chart != "" || module.Source.Declaration != "" {
		return renderChartSource(ctx, dir, module)
	}

	if module.Glob {
		return readManifestGlob(dir, module.Manifest)
	}

	if module.Manifest != "" {
		return readManifests(dir, module.Manifest)
	}

	path, err := checkoutPath(dir, module.Path)
	if err != nil {
		return nil, err
	}

	return renderKustomize(ctx, path)
}

func renderKustomize(ctx context.Context, path string) ([]byte, error) {
	render := exec.CommandContext(ctx, "kubectl")
	render.Args = append(render.Args, "kustomize", path)

	return command(render, nil)
}

func renderChart(ctx context.Context, dir string, module module) ([]byte, error) {
	chart, err := checkoutPath(dir, module.Chart)
	if err != nil {
		return nil, err
	}

	render := exec.CommandContext(ctx, "helm")
	render.Args = append(
		render.Args,
		"template",
		module.Name,
		chart,
		"--namespace="+module.Namespace,
	)

	if module.SkipHooks {
		render.Args = append(render.Args, "--no-hooks")
	}

	files := module.ValuesFiles
	if module.Values != "" {
		files = []string{module.Values}
	}

	for _, file := range files {
		values, err := checkoutPath(dir, file)
		if err != nil {
			return nil, err
		}

		render.Args = append(render.Args, "--values="+values)
	}

	if len(module.ArtifactBindings) != 0 {
		if module.ChartSettings == nil {
			module.ChartSettings = make(map[string]any)
		}

		err := bindChartArtifacts(module.ChartSettings, module.ArtifactBindings)
		if err != nil {
			return nil, err
		}
	}

	if module.ChartSettings == nil {
		return command(render, nil)
	}

	input, err := json.Marshal(module.ChartSettings)
	if err != nil {
		return nil, fmt.Errorf("encode component chart settings: %w", err)
	}

	render.Args = append(render.Args, "--values=-")

	return command(render, input)
}

func validateTarget(config settings, stack stack) error {
	if len(stack.Services) == 0 {
		return nil
	}

	if config.namespace == "" {
		return errNamespace
	}

	if config.imagePrefix == "" {
		return errImagePrefix
	}

	return nil
}

func checkoutPath(dir, relative string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve checkout: %w", err)
	}

	path, err := filepath.EvalSymlinks(filepath.Join(root, relative))
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", relative, err)
	}

	location, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(location) {
		return "", fmt.Errorf("%s: %w", relative, errCheckoutPath)
	}

	return path, nil
}

type serviceManifest struct {
	APIVersion string  `json:"apiVersion"`
	Kind       string  `json:"kind"`
	Metadata   target  `json:"metadata"`
	Spec       service `json:"spec"`
}

type target struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

func appendServices(
	manifests []manifest,
	services map[string]service,
	namespace string,
) ([]manifest, error) {
	for _, name := range slices.Sorted(maps.Keys(services)) {
		data, err := json.Marshal(serviceManifest{
			APIVersion: api.Version,
			Kind:       api.Kind,
			Metadata:   target{Name: name, Namespace: namespace},
			Spec:       services[name],
		})
		if err != nil {
			return nil, fmt.Errorf("encode service %s: %w", name, err)
		}

		manifests = append(
			manifests,
			manifest{name: name, namespace: namespace, data: data, waitForArgoAPI: false},
		)
	}

	return manifests, nil
}

func applyStack(ctx context.Context, manifests []manifest, mode applyMode) error {
	for _, manifest := range manifests {
		apply := exec.CommandContext(ctx, "kubectl")
		apply.Args = append(
			apply.Args,
			"apply",
			"--server-side",
			"--field-manager="+fieldManager,
			"-f",
			"-",
		)

		if mode.force() {
			apply.Args = append(apply.Args, "--force-conflicts")
		}

		if mode.dryRun() {
			apply.Args = append(apply.Args, "--dry-run=server", "-o", "json")
		}

		if manifest.namespace != "" {
			apply.Args = append(apply.Args, "--namespace="+manifest.namespace)
		}

		output, err := applyCommand(apply, manifest.data)
		if err != nil {
			return fmt.Errorf("apply %s: %w", manifest.name, err)
		}

		if mode.dryRun() {
			err = reviewManifest(ctx, manifest, output)
			if err != nil {
				return err
			}
		} else {
			log.Print(strings.TrimSpace(string(output)))
		}

		if manifest.waitForArgoAPI && !mode.dryRun() {
			err = waitForArgoAPI(ctx)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func command(cmd *exec.Cmd, input []byte) ([]byte, error) {
	var stderr bytes.Buffer

	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = &stderr

	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", cmd.Args[0], err, strings.TrimSpace(stderr.String()))
	}

	return output, nil
}
