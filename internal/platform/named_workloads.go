package platform

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	workloadsKey        = "workloads"
	workloadSpecKey     = "spec"
	workloadReplicasKey = "replicas"
)

var chartValueKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type namedWorkload struct {
	workloadResources
	podPlacement

	Image     imageSelection `toml:"image"`
	Namespace string         `toml:"namespace"`
	Command   []string       `toml:"command"`
	Replicas  *int           `toml:"replicas"`
}

func renderNamedWorkloads(
	workloads map[string]namedWorkload,
	namespace string,
) ([]manifest, error) {
	result := make([]manifest, 0, len(workloads))
	for _, name := range slices.Sorted(maps.Keys(workloads)) {
		workload := workloads[name]
		target := namespace
		if workload.Namespace != "" {
			target = workload.Namespace
		}

		entry, err := workload.manifest(name, target)
		if err != nil {
			return nil, fmt.Errorf("workload %s: %w", name, err)
		}

		result = append(result, entry)
	}

	return result, nil
}

func (workload namedWorkload) manifest(name, namespace string) (manifest, error) {
	if !helmReleaseName.MatchString(name) || !helmReleaseName.MatchString(namespace) {
		return manifest{}, errImageBinding
	}

	err := workload.validate()
	if err != nil {
		return manifest{}, err
	}

	replicas := 1
	if workload.Replicas != nil {
		replicas = *workload.Replicas
	}
	image := workload.Image.Literal
	if workload.Image.From != "" {
		image = artifactMarker(workload.Image.From)
	}
	if image == "" || replicas < 0 {
		return manifest{}, errImageBinding
	}

	container := map[string]any{
		argoNameKey: name, "image": image, "resources": workload.values(),
	}
	if len(workload.Command) != 0 {
		container["command"] = workload.Command
	}

	pod := map[string]any{"containers": []map[string]any{container}}
	configurePlacement(pod, workload.podPlacement)
	labels := map[string]string{"app.kubernetes.io/name": name}
	object := map[string]any{
		apiVersionKey: "apps/v1", kindKey: deploymentKind,
		metadataKey: map[string]string{argoNameKey: name, "namespace": namespace},
		workloadSpecKey: map[string]any{
			workloadReplicasKey: replicas,
			"selector":          map[string]any{"matchLabels": labels},
			"template": map[string]any{
				metadataKey:     map[string]any{"labels": labels},
				workloadSpecKey: pod,
			},
		},
	}

	data, err := json.Marshal(object)
	if err != nil {
		return manifest{}, fmt.Errorf("encode workload: %w", err)
	}

	return manifest{name: name, namespace: namespace, data: data, waitForArgoAPI: false}, nil
}

func bindChartArtifacts(values map[string]any, bindings map[string]string) error {
	for _, path := range slices.Sorted(maps.Keys(bindings)) {
		name := bindings[path]
		if !helmReleaseName.MatchString(name) {
			return errImageBinding
		}

		parts := strings.Split(path, ".")
		target := values
		for _, part := range parts {
			if !chartValueKey.MatchString(part) {
				return errImageBinding
			}

			target = argoMap(target, part)
		}

		repository, digest, _ := strings.Cut(artifactMarker(name), "@")
		target["repository"] = repository
		target["tag"] = "locked"
		target["digest"] = digest
	}

	return nil
}
