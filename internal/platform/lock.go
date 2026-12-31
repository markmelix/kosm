package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

const (
	lockSchema = 1
	LockName   = "kosm.lock"
)

var (
	errStaleLock  = errors.New("kosm.lock differs from the resolved declarations")
	errLockSchema = errors.New("unsupported or invalid kosm.lock schema")
	errLockScope  = errors.New(
		"locked deployment requires a platform context or an explicit namespace",
	)
	errLockObject = errors.New("invalid or unauthorized resource in kosm.lock")
)

type CompileOptions struct {
	ResultsFile      string
	SourceRevision   string
	Namespace        string
	ImagePrefix      string
	RuntimePath      string
	Check            bool
	RefreshComponent string
	Refresh          bool
}

type lockedPlan struct {
	Artifacts     map[string]artifactResolution `json:"artifacts,omitempty"`
	Bindings      []lockedBinding               `json:"imageBindings,omitempty"`
	Charts        map[string]chartResolution    `json:"charts,omitempty"`
	SchemaVersion int                           `json:"schemaVersion"`
	Inputs        []string                      `json:"inputs"`
	InputSHA256   string                        `json:"inputSha256"`
	RuntimePath   string                        `json:"runtimePath,omitempty"`
	Sources       map[string]chartSource        `json:"sources,omitempty"`
	Catalog       map[string]string             `json:"argoApplications,omitempty"`
	Objects       []lockedObject                `json:"objects"`
	Secrets       []secretReference             `json:"secretReferences,omitempty"`
	Images        map[string]string             `json:"images,omitempty"`
	Integrations  integrationPlan               `json:"integrations,omitzero"`
}

type integrationPlan struct {
	AuthentikBootstrapNamespace string `json:"authentikBootstrapNamespace,omitempty"`
	AuthentikNamespace          string `json:"authentikNamespace,omitempty"`
	ArgoHost                    string `json:"argoHost,omitempty"`
	ArgoOIDCClientID            string `json:"argoOidcClientId,omitempty"`
	ArgoOIDCSecretKey           string `json:"argoOidcSecretKey,omitempty"`
	ArgoRequiresRedis           bool   `json:"argoRequiresExistingRedis,omitempty"`
}

type secretReference struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type lockedObject struct {
	Component      string     `json:"component"`
	Identity       string     `json:"identity"`
	Namespace      string     `json:"namespace,omitempty"`
	WaitForArgoAPI bool       `json:"waitForArgoApi,omitempty"`
	Object         planObject `json:"object"`
}

func Compile(ctx context.Context, root, filename string, options CompileOptions) error {
	if options.RuntimePath == "" {
		previous, err := readLock(filename)
		if err == nil {
			options.RuntimePath = previous.RuntimePath
		}
	}

	var config settings
	config.namespace = options.Namespace
	config.imagePrefix = options.ImagePrefix
	config.runtimePath = options.RuntimePath
	config.offline = true
	declaration, err := loadStack(config, root)
	if err != nil {
		return err
	}

	err = resolveSources(ctx, &declaration, filename, options)
	if err != nil {
		return err
	}

	charts, cleanup, err := resolveCharts(ctx, &declaration, filename)
	if err != nil {
		return err
	}

	defer cleanup()

	vars, err := renderStack(ctx, config, declaration, root)
	if err != nil {
		return err
	}

	plan, err := compilePlan(ctx, root, options, declaration, vars)
	if err != nil {
		return err
	}

	plan.Charts = charts
	err = resolvePlanImages(ctx, root, filename, declaration, &plan, options)
	if err != nil {
		return err
	}

	err = lockImages(ctx, &plan, filename, options)
	if err != nil {
		return err
	}

	return saveLock(filename, plan, options.Check)
}

func compilePlan(
	ctx context.Context,
	root string,
	options CompileOptions,
	config stack,
	manifests []manifest,
) (lockedPlan, error) {
	var plan lockedPlan

	inputs, err := compilerInputs(root, config, options.RuntimePath)
	if err != nil {
		return plan, err
	}

	fingerprint, err := sourceFingerprint(ctx, root, inputs)
	if err != nil {
		return plan, err
	}

	plan.SchemaVersion = lockSchema
	plan.InputSHA256 = fingerprint
	plan.Inputs = inputs
	plan.RuntimePath = options.RuntimePath
	plan.Sources = make(map[string]chartSource)
	plan.Integrations = compileIntegrations(config)

	for _, module := range config.Modules {
		if module.Argo != nil && module.Argo.OIDC.ExternalClient {
			plan.Secrets = append(
				plan.Secrets,
				secretReference{Namespace: argoNamespace, Name: "argocd-secret"},
			)
		}

		if module.Source.Repository != "" {
			plan.Sources[module.Name] = module.Source
		}
	}

	seen := make(map[string]bool)
	for _, entry := range manifests {
		decoder := yaml.NewDecoder(bytes.NewReader(entry.data))
		for {
			var object planObject
			err := decoder.Decode(&object)
			if errors.Is(err, io.EOF) {
				break
			}

			if err != nil {
				return plan, fmt.Errorf("%w: %s", errRenderedResource, entry.name)
			}

			err = plan.addObject(entry, object, seen)
			if err != nil {
				return plan, err
			}
		}
	}

	return plan, nil
}

func (plan *lockedPlan) addObject(entry manifest, object planObject, seen map[string]bool) error {
	if len(object) == 0 {
		return nil
	}

	if object[kindKey] == "List" {
		for _, item := range array(object["items"]) {
			err := plan.addObject(entry, mapping(item), seen)
			if err != nil {
				return err
			}
		}

		return nil
	}

	identity := objectIdentity(object, entry.namespace)
	if identity == "" || seen[identity] {
		return fmt.Errorf("%w: %s (%s)", errLockObject, entry.name, identity)
	}

	seen[identity] = true

	err := plan.addCatalogEntry(identity, object)
	if err != nil {
		return err
	}

	metadata := mapping(object[metadataKey])
	namespace := objectNamespace(metadata, entry.namespace)

	if object[kindKey] == secretKind &&
		(len(mapping(object["data"])) != 0 || len(mapping(object["stringData"])) != 0) {
		name, _ := metadata["name"].(string)
		if namespace == "" {
			return fmt.Errorf("%w: Secret reference requires a namespace: %s", errLockObject, name)
		}

		plan.Secrets = append(plan.Secrets, secretReference{Namespace: namespace, Name: name})

		return nil
	}

	if object[kindKey] == secretKind {
		delete(object, "data")
		delete(object, "stringData")
	}

	plan.Objects = append(plan.Objects, lockedObject{
		Component: entry.name,
		Identity:  identity,
		Namespace: namespace,
		WaitForArgoAPI: entry.waitForArgoAPI && object[kindKey] == "CustomResourceDefinition" &&
			metadata["name"] == "applications.argoproj.io",
		Object: object,
	})

	return nil
}

func objectNamespace(metadata planObject, fallback string) string {
	declared, _ := metadata["namespace"].(string)
	if declared != "" {
		return declared
	}

	return fallback
}

func (plan *lockedPlan) addCatalogEntry(identity string, object planObject) error {
	if object[kindKey] == "Application" && object[apiVersionKey] == "argoproj.io/v1alpha1" {
		data, err := json.Marshal(object)
		if err != nil {
			return fmt.Errorf("encode delegated application %s: %w", identity, err)
		}

		if plan.Catalog == nil {
			plan.Catalog = make(map[string]string)
		}

		plan.Catalog[identity] = fmt.Sprintf("%x", sha256.Sum256(data))
	}

	return nil
}

func saveLock(filename string, plan lockedPlan, check bool) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return fmt.Errorf("encode lock: %w", err)
	}

	data = append(data, '\n')
	if check {
		existing, err := readLockBytes(filename)
		if err != nil {
			return fmt.Errorf("read lock: %w", err)
		}

		if !bytes.Equal(existing, data) {
			return errStaleLock
		}

		return nil
	}

	return replaceLock(filename, data)
}

func replaceLock(filename string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(filename), ".kosm-lock-*")
	if err != nil {
		return fmt.Errorf("create lock: %w", err)
	}

	defer func() { _ = os.Remove(file.Name()) }()

	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return fmt.Errorf("write lock: %w", errors.Join(err, closeErr))
	}

	err = os.Rename(file.Name(), filename)
	if err != nil {
		return fmt.Errorf("replace lock: %w", err)
	}

	return nil
}

func readLock(filename string) (lockedPlan, error) {
	var plan lockedPlan

	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return plan, fmt.Errorf("open lock directory: %w", err)
	}

	defer func() { _ = root.Close() }()

	file, err := root.Open(filepath.Base(filename))
	if err != nil {
		return plan, fmt.Errorf("open lock: %w", err)
	}

	defer func() { _ = file.Close() }()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()

	err = decoder.Decode(&plan)
	if err != nil {
		return plan, fmt.Errorf("decode lock: %w", err)
	}

	var extra json.RawMessage
	err = decoder.Decode(&extra)
	if !errors.Is(err, io.EOF) || plan.SchemaVersion != lockSchema || len(plan.Objects) == 0 {
		return plan, errLockSchema
	}

	return plan, nil
}

func readLockBytes(filename string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return nil, fmt.Errorf("open lock directory: %w", err)
	}

	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(filepath.Base(filename))
	if err != nil {
		return nil, fmt.Errorf("read lock: %w", err)
	}

	return data, nil
}
