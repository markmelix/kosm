package platform

import (
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
)

const (
	serverKey                = "server"
	typeKey                  = "type"
	memoryKey                = "memory"
	existingSecretKey        = "existingSecret"
	postgresqlKey            = "postgresql"
	hostsKey                 = "hosts"
	mountPathKey             = "mountPath"
	readOnlyKey              = "readOnly"
	keyKey                   = "key"
	authentikFSGroup         = 1000
	authentikPlacementWeight = 80
	secretNameKey            = "secretName"
)

const workerKey = "worker"

const timeoutSecondsKey = "timeoutSeconds"

type authentikSettings struct {
	podPlacement

	Enabled        *bool  `toml:"enabled"`
	URL            string `toml:"url"`
	Namespace      string `toml:"namespace"`
	Version        string `toml:"version"`
	ChartSHA256    string `toml:"chart_sha256"`
	ImageDigest    string `toml:"image_digest"`
	RuntimeSecret  string `toml:"runtime_secret"`
	ServiceAccount string `toml:"service_account"`

	BootstrapTaint string          `toml:"bootstrap_taint"`
	Database       databaseBinding `toml:"database"`
	Ingress        ingressSettings `toml:"ingress"`

	Workloads  authentikWorkloads  `toml:"workloads"`
	Extensions authentikExtensions `toml:"extensions"`
}

type authentikWorkloads struct {
	Server authentikWorkload `toml:"server"`
	Worker authentikWorkload `toml:"worker"`
}

type authentikWorkload struct {
	workloadResources
	podPlacement

	Replicas     int               `toml:"replicas"`
	MinAvailable int               `toml:"min_available"`
	Rollout      rolloutSettings   `toml:"rollout"`
	Probes       workloadProbes    `toml:"probes"`
	Env          map[string]string `toml:"env"`
}

type authentikExtensions struct {
	MountedFiles      []mountedFile        `toml:"mounted_files"`
	Blueprints        []authentikBlueprint `toml:"blueprints"`
	OptionalBlueprint string               `toml:"optional_blueprint"`
}

func (s *stack) decodeAuthentik(
	metadata *toml.MetaData,
	instance string,
	table toml.Primitive,
) error {
	var profile authentikSettings

	err := metadata.PrimitiveDecode(table, &profile)
	if err != nil {
		return fmt.Errorf("decode Authentik settings: %w", err)
	}

	if profile.URL != "" && !validAuthentikOrigin(profile.URL) {
		return errAuthentikURL
	}

	if profile.Enabled != nil && !*profile.Enabled {
		return nil
	}

	if profile.Namespace == "" {
		profile.Namespace = defaultIdentityNamespace
	}

	err = s.resolveAuthentikProfile(&profile)
	if err != nil {
		return err
	}

	err = s.checkSingleton(authentikComponent)
	if err != nil {
		return err
	}

	var component module
	component.Instance = instance
	component.Name = authentikComponent
	component.Namespace = profile.Namespace
	component.URL = profile.URL
	component.Identity = &profile
	s.Modules = append(s.Modules, component)

	return nil
}

func (s *stack) resolveAuthentikProfile(profile *authentikSettings) error {
	err := s.resolveDatabase(&profile.Database)
	if err != nil {
		return err
	}

	profile.Ingress = profile.Ingress.withDefaults(s.Defaults.Ingress)
	err = validateMountedFiles(profile.Extensions.MountedFiles)
	if err != nil {
		return err
	}

	for _, workload := range []authentikWorkload{profile.Workloads.Server, profile.Workloads.Worker} {
		err = workload.validate()
		if err != nil {
			return err
		}
	}

	if profile.Database.Host != "" &&
		(profile.Database.CredentialSecret == "" || profile.Database.CASecret == "" || profile.RuntimeSecret == "") {
		return fmt.Errorf(
			"%w: Authentik with an external database requires runtime, password and CA Secrets",
			errInvalidModule,
		)
	}

	return nil
}

func validateMountedFiles(files []mountedFile) error {
	for _, asset := range files {
		if (asset.Workload != "server" && asset.Workload != workerKey) || asset.Name == "" ||
			asset.ConfigMap == "" || asset.Key == "" || !filepath.IsLocal(asset.File) || !filepath.IsAbs(asset.Mount) {
			return errInvalidModule
		}
	}

	return nil
}

func (a *authentikSettings) existingValues(dir string) (map[string]any, error) {
	objects, names, err := a.extensionObjects(dir)
	if err != nil {
		return nil, err
	}

	server := a.workloadValues("server", a.Workloads.Server)
	worker := a.workloadValues(workerKey, a.Workloads.Worker)
	a.configureExtensions(server, worker)

	if a.URL != "" {
		server[ingressKey] = a.ingressValues()
	}

	return map[string]any{
		"blueprints":        map[string]any{"configMaps": names},
		"additionalObjects": objects,
		authentikComponent: map[string]any{
			existingSecretKey: map[string]string{secretNameKey: a.RuntimeSecret},
			"error_reporting": map[string]bool{argoEnabledKey: false, "send_pii": false},
		},
		"geoip":          map[string]bool{argoEnabledKey: false},
		"global":         a.globalValues(),
		postgresqlKey:    map[string]bool{argoEnabledKey: false},
		"serviceAccount": map[string]bool{createKey: a.ServiceAccount == ""},
		serverKey:        server,
		workerKey:        worker,
	}, nil
}

func (a *authentikSettings) ingressValues() map[string]any {
	endpoint, _ := url.Parse(a.URL)
	hosts := []string{endpoint.Hostname()}
	ingress := map[string]any{
		argoEnabledKey:     true,
		hostsKey:           hosts,
		"ingressClassName": a.Ingress.Class,
	}

	if a.Ingress.Issuer != "" {
		ingress[annotationsKey] = map[string]string{
			issuerAnnotation: a.Ingress.Issuer,
		}
	}

	if a.Ingress.TLSSecret != "" {
		ingress[tlsKey] = []map[string]any{{hostsKey: hosts, secretNameKey: a.Ingress.TLSSecret}}
	}

	return ingress
}

func (a *authentikSettings) globalValues() map[string]any {
	caPath := a.Database.CAMount
	if caPath == "" {
		caPath = "/etc/kosm-authentik-db"
	}

	global := map[string]any{
		"env": []map[string]any{
			{argoNameKey: "AUTHENTIK_POSTGRESQL__HOST", valueKey: a.Database.Host},
			{argoNameKey: "AUTHENTIK_POSTGRESQL__SSLMODE", valueKey: "verify-full"},
			{argoNameKey: "AUTHENTIK_POSTGRESQL__SSLROOTCERT", valueKey: caPath + "/ca.crt"},
			{argoNameKey: "AUTHENTIK_POSTGRESQL__PASSWORD", "valueFrom": map[string]any{
				"secretKeyRef": map[string]string{
					argoNameKey: a.Database.CredentialSecret,
					keyKey:      "password",
				},
			}},
		},
		imageKey: map[string]string{tagKey: a.Version, "digest": a.ImageDigest},
		"deploymentStrategy": map[string]any{
			typeKey:          "RollingUpdate",
			rollingUpdateKey: map[string]int{maxUnavailableKey: 1, maxSurgeKey: 1},
		},
		"securityContext": map[string]int{"fsGroup": authentikFSGroup},
		"volumes": []map[string]any{
			{
				argoNameKey: a.Database.CASecret,
				secretKey:   map[string]string{secretNameKey: a.Database.CASecret},
			},
		},
		"volumeMounts": []map[string]any{
			{argoNameKey: a.Database.CASecret, mountPathKey: caPath, readOnlyKey: true},
		},
	}

	if a.BootstrapTaint != "" {
		global["tolerations"] = []map[string]string{
			{
				keyKey:      a.BootstrapTaint,
				operatorKey: "Equal",
				valueKey:    enabledLabel,
				"effect":    "NoSchedule",
			},
		}
	}

	return global
}

func (a *authentikSettings) workloadValues(
	component string,
	specs authentikWorkload,
) map[string]any {
	values := map[string]any{
		"containerSecurityContext":     map[string]bool{"runAsNonRoot": true},
		"automountServiceAccountToken": false,
		"replicas":                     specs.Replicas,
		"pdb": map[string]any{
			argoEnabledKey: specs.MinAvailable > 0,
			"minAvailable": specs.MinAvailable,
		},
		resourcesKey:         specs.values(),
		"affinity":           a.authentikAffinity(component, specs.podPlacement),
		"serviceAccountName": a.ServiceAccount,
	}

	placement := specs.podPlacement
	if placement.Node == "" {
		placement.Node = a.Node
	}

	configurePlacement(values, podPlacement{Node: placement.Node, PreferredNodes: nil})
	specs.Probes.apply(values)
	if rollout := specs.Rollout.values(); rollout != nil {
		values["deploymentStrategy"] = rollout
	}
	if len(specs.Env) > 0 {
		env := make([]map[string]string, 0, len(specs.Env))
		for _, name := range slices.Sorted(maps.Keys(specs.Env)) {
			env = append(env, map[string]string{argoNameKey: name, valueKey: specs.Env[name]})
		}

		values["env"] = env
	}

	return values
}

func (a *authentikSettings) authentikAffinity(
	component string,
	placement podPlacement,
) map[string]any {
	preferred := placement.PreferredNodes
	if preferred == nil {
		preferred = a.PreferredNodes
	}

	affinity := map[string]any{
		"podAntiAffinity": map[string]any{
			"requiredDuringSchedulingIgnoredDuringExecution": []map[string]any{
				{
					"topologyKey": hostnameLabel,
					"labelSelector": map[string]any{"matchLabels": map[string]string{
						"app.kubernetes.io/instance":  authentikComponent,
						"app.kubernetes.io/component": component,
					}},
				},
			},
		},
	}
	if len(preferred) > 0 {
		affinity["nodeAffinity"] = map[string]any{
			"preferredDuringSchedulingIgnoredDuringExecution": []map[string]any{
				{
					"weight": authentikPlacementWeight,
					"preference": map[string]any{"matchExpressions": []map[string]any{{
						keyKey: hostnameLabel, operatorKey: "In", valuesKey: preferred,
					}}},
				},
			},
		}
	}

	return affinity
}
