package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const webConfigMapName = "authentik-ui-language-v2"

type authentikBlueprint struct {
	Name string `toml:"name"`
	File string `toml:"file"`
}

var pgAdminDatabaseName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,55}$`)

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

	objects, names, err = appendPgAdminGroups(root.FS(), ext.PgAdminDatabases, objects, names)
	if err != nil {
		return nil, nil, err
	}

	if ext.WebSettings != "" {
		data, err := fs.ReadFile(root.FS(), ext.WebSettings)
		if err != nil {
			return nil, nil, fmt.Errorf("read Authentik web settings: %w", err)
		}

		settings := authentikConfigMap(webConfigMapName, "ui_language.py", string(data))
		settings["immutable"] = true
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

func appendPgAdminGroups(
	root fs.FS, source string, objects []map[string]any, names []string,
) ([]map[string]any, []string, error) {
	if source == "" {
		return objects, names, nil
	}

	data, err := fs.ReadFile(root, source)
	if err != nil {
		return nil, nil, fmt.Errorf("read pgAdmin database inventory: %w", err)
	}

	var inventory struct {
		Databases map[string][]string `yaml:"pgadminDatabases"`
	}

	err = yaml.Unmarshal(data, &inventory)
	if err != nil {
		return nil, nil, fmt.Errorf("decode pgAdmin database inventory: %w", err)
	}

	groups, err := pgAdminGroups(inventory.Databases)
	if err != nil {
		return nil, nil, err
	}

	const name = "authentik-pgadmin-groups"

	return append(
			objects,
			authentikConfigMap(name, "pgadmin-groups.yaml", groups),
		), append(
			names,
			name,
		), nil
}

func pgAdminGroups(inventory map[string][]string) (string, error) {
	var blueprint strings.Builder
	blueprint.WriteString("version: 1\nmetadata:\n  name: Socrat pgAdmin database groups\nentries:")
	if len(inventory) == 0 {
		return blueprint.String() + " []\n", nil
	}

	seen := make(map[string]bool)
	for _, cluster := range slices.Sorted(maps.Keys(inventory)) {
		for _, database := range inventory[cluster] {
			key, err := pgAdminGroupKey(cluster, database, seen)
			if err != nil {
				return "", err
			}

			for _, role := range []string{"reader", "writer"} {
				fmt.Fprintf(&blueprint, "\n  - model: authentik_core.group\n    state: created\n"+
					"    identifiers: {name: %q}\n    attrs: {is_superuser: false}", "pgadmin-"+role+"-"+key)
			}
		}
	}

	return blueprint.String() + "\n", nil
}

func pgAdminGroupKey(cluster, database string, seen map[string]bool) (string, error) {
	if !pgAdminDatabaseName.MatchString(database) || strings.HasPrefix(database, "pg_") ||
		slices.Contains(
			[]string{"pgadmin", "pgadmin_wishlist", "template0", "template1"},
			database,
		) {
		return "", fmt.Errorf("%w: pgAdmin database %q", errInvalidModule, database)
	}

	key := database
	if database == "postgres" || database == "app" {
		key = cluster + "-" + database
	}

	if seen[key] {
		return "", fmt.Errorf("%w: duplicate pgAdmin database identity %q", errInvalidModule, key)
	}

	seen[key] = true

	return key, nil
}

func (a *authentikSettings) configureWebExtensions(server, worker map[string]any) {
	ext := a.Extensions
	var env []map[string]string
	if ext.WebSettings != "" {
		server["volumes"] = []map[string]any{
			{
				argoNameKey: "ui-language",
				"configMap": map[string]string{argoNameKey: webConfigMapName},
			},
		}
		server["volumeMounts"] = []map[string]any{{
			argoNameKey: "ui-language", mountPathKey: "/authentik/root/ui_language.py",
			"subPath": "ui_language.py", readOnlyKey: true,
		}}
		env = append(
			env,
			map[string]string{
				argoNameKey: "DJANGO_SETTINGS_MODULE",
				valueKey:    "authentik.root.ui_language",
			},
		)
	}

	if ext.DisableWebJIT {
		options := base64.StdEncoding.EncodeToString([]byte(`{"options":"-c jit=off"}`))
		env = append(
			env,
			map[string]string{
				argoNameKey: "AUTHENTIK_POSTGRESQL__CONN_OPTIONS",
				valueKey:    options,
			},
		)
	}

	if len(env) != 0 {
		server["env"] = env
	}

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
