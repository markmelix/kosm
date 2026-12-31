package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type authentikBlueprint struct {
	Name string `toml:"name"`
	File string `toml:"file"`
}

type mountedFile struct {
	Name      string `toml:"name"`
	ConfigMap string `toml:"config_map"`
	File      string `toml:"file"`
	Key       string `toml:"key"`
	Mount     string `toml:"mount"`
	Workload  string `toml:"workload"`
	Immutable bool   `toml:"immutable"`
}

func (a *authentikSettings) extensionObjects(dir string) ([]map[string]any, []string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("open Authentik assets: %w", err)
	}

	defer func() { _ = root.Close() }()

	ext := a.Extensions
	objects := make([]map[string]any, 0, len(ext.Blueprints))
	names := make([]string, 0, len(ext.Blueprints)+1)

	for _, blueprint := range ext.Blueprints {
		data, err := fs.ReadFile(root.FS(), blueprint.File)
		if err != nil {
			return nil, nil, fmt.Errorf("read Authentik blueprint: %w", err)
		}

		objects = append(
			objects,
			authentikConfigMap(blueprint.Name, filepath.Base(blueprint.File), string(data)),
		)
		names = append(names, blueprint.Name)
	}

	for _, asset := range ext.MountedFiles {
		data, err := fs.ReadFile(root.FS(), asset.File)
		if err != nil {
			return nil, nil, fmt.Errorf("read authentik mounted file: %w", err)
		}

		settings := authentikConfigMap(asset.ConfigMap, asset.Key, string(data))
		if asset.Immutable {
			settings["immutable"] = true
		}

		objects = append(objects, settings)
	}

	return objects, names, nil
}

func authentikConfigMap(name, key, data string) map[string]any {
	return map[string]any{
		apiVersionKey: "v1", kindKey: "ConfigMap",
		metadataKey: map[string]string{argoNameKey: name},
		"data":      map[string]string{key: data},
	}
}

func (a *authentikSettings) configureExtensions(server, worker map[string]any) {
	ext := a.Extensions

	if ext.OptionalBlueprint != "" {
		name := "blueprints-cm-" + ext.OptionalBlueprint
		worker["volumes"] = []map[string]any{
			{
				argoNameKey: name,
				"configMap": map[string]any{argoNameKey: ext.OptionalBlueprint, "optional": true},
			},
		}
		worker["volumeMounts"] = []map[string]any{
			{
				argoNameKey:  name,
				mountPathKey: "/blueprints/mounted/cm-" + ext.OptionalBlueprint,
				readOnlyKey:  true,
			},
		}
	}

	for _, asset := range ext.MountedFiles {
		target := server
		if asset.Workload == workerKey {
			target = worker
		}

		volumes, _ := target["volumes"].([]map[string]any)
		mounts, _ := target["volumeMounts"].([]map[string]any)
		target["volumes"] = append(volumes, map[string]any{
			argoNameKey: asset.Name, "configMap": map[string]string{argoNameKey: asset.ConfigMap},
		})
		target["volumeMounts"] = append(mounts, map[string]any{
			argoNameKey:  asset.Name,
			mountPathKey: asset.Mount,
			"subPath":    asset.Key,
			readOnlyKey:  true,
		})
	}
}

func preserveAuthentikPolicy(
	ctx context.Context,
	data []byte,
	profile *authentikSettings,
) ([]byte, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var result bytes.Buffer
	encoder := yaml.NewEncoder(&result)

	for ctx.Err() == nil {
		var resource map[string]any
		err := decoder.Decode(&resource)
		if errors.Is(err, io.EOF) {
			return result.Bytes(), nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode rendered Authentik resource: %w", err)
		}
		if len(resource) == 0 {
			continue
		}

		applyAuthentikPolicy(resource, profile.Ingress.PreferNode)

		err = encoder.Encode(resource)
		if err != nil {
			return nil, fmt.Errorf("encode rendered Authentik resource: %w", err)
		}
	}

	return nil, fmt.Errorf("preserve Authentik resource policy: %w", ctx.Err())
}

func applyAuthentikPolicy(resource map[string]any, preferNode bool) {
	name := argoMap(resource, metadataKey)[argoNameKey]
	switch resource[kindKey] {
	case "PodDisruptionBudget":
		argoMap(resource, "spec")["unhealthyPodEvictionPolicy"] = "IfHealthyBudget"
	case "Service":
		if preferNode && name == "authentik-server" {
			argoMap(resource, metadataKey)[annotationsKey] = map[string]string{
				"traefik.ingress.kubernetes.io/service.nativelb": enabledLabel,
			}
			argoMap(resource, "spec")["trafficDistribution"] = "PreferSameNode"
		}
	}
}
