package platform

import (
	"fmt"
	"net/url"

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

const timeoutSecondsKey = "timeoutSeconds"

type authentikSettings struct {
	Enabled        *bool               `toml:"enabled"`
	URL            string              `toml:"url"`
	Namespace      string              `toml:"namespace"`
	Version        string              `toml:"version"`
	ImageDigest    string              `toml:"image_digest"`
	RuntimeSecret  string              `toml:"runtime_secret"`
	ServiceAccount string              `toml:"service_account"`
	PreferredNodes []string            `toml:"preferred_nodes"`
	BootstrapTaint string              `toml:"bootstrap_taint"`
	Database       authentikDatabase   `toml:"database"`
	Ingress        authentikIngress    `toml:"ingress"`
	Server         authentikWorkload   `toml:"server"`
	Worker         authentikWorkload   `toml:"worker"`
	Extensions     authentikExtensions `toml:"extensions"`
}

type authentikDatabase struct {
	Host           string `toml:"host"`
	PasswordSecret string `toml:"password_secret"`
	CASecret       string `toml:"ca_secret"`
	CAMount        string `toml:"ca_mount"`
}

type authentikIngress struct {
	Class      string `toml:"class"`
	Issuer     string `toml:"issuer"`
	TLSSecret  string `toml:"tls_secret"`
	PreferNode bool   `toml:"prefer_node"`
}

type authentikWorkload struct {
	Replicas         int    `toml:"replicas"`
	MinAvailable     int    `toml:"min_available"`
	CPU              string `toml:"cpu"`
	Memory           string `toml:"memory"`
	MemoryLimit      string `toml:"memory_limit"`
	Storage          string `toml:"storage"`
	StorageLimit     string `toml:"storage_limit"`
	StartupTimeout   int    `toml:"startup_timeout"`
	LivenessTimeout  int    `toml:"liveness_timeout"`
	LivenessFailures int    `toml:"liveness_failures"`
}

type authentikExtensions struct {
	Blueprints        []authentikBlueprint `toml:"blueprints"`
	OptionalBlueprint string               `toml:"optional_blueprint"`
	PgAdminDatabases  string               `toml:"pgadmin_databases"`
	WebSettings       string               `toml:"web_settings"`
	DisableWebJIT     bool                 `toml:"disable_web_jit"`
}

func (s *stack) decodeAuthentik(metadata *toml.MetaData, table toml.Primitive) error {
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

	if profile.Database.Host != "" &&
		(profile.Database.PasswordSecret == "" || profile.Database.CASecret == "" || profile.RuntimeSecret == "") {
		return fmt.Errorf(
			"%w: Authentik with an external database requires runtime, password and CA Secrets",
			errInvalidModule,
		)
	}

	var component module
	component.Name = authentikComponent
	component.Namespace = profile.Namespace
	component.URL = profile.URL
	component.Identity = &profile
	s.Modules = append(s.Modules, component)

	return nil
}

func (a *authentikSettings) existingValues(dir string) (map[string]any, error) {
	objects, names, err := a.extensionObjects(dir)
	if err != nil {
		return nil, err
	}

	server := a.workloadValues("server", a.Server)
	worker := a.workloadValues("worker", a.Worker)
	a.configureWebExtensions(server, worker)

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
		"serviceAccount": map[string]bool{"create": a.ServiceAccount == ""},
		serverKey:        server,
		"worker":         worker,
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
					argoNameKey: a.Database.PasswordSecret,
					keyKey:      "password",
				},
			}},
		},
		imageKey: map[string]string{tagKey: a.Version, "digest": a.ImageDigest},
		"deploymentStrategy": map[string]any{
			typeKey:         "RollingUpdate",
			"rollingUpdate": map[string]int{"maxUnavailable": 1, "maxSurge": 1},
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
	limits, requests := specs.resources()
	values := map[string]any{
		"containerSecurityContext":     map[string]bool{"runAsNonRoot": true},
		"automountServiceAccountToken": false,
		"replicas":                     specs.Replicas,
		"pdb": map[string]any{
			argoEnabledKey: specs.MinAvailable > 0,
			"minAvailable": specs.MinAvailable,
		},
		resourcesKey:         map[string]any{limitsKey: limits, requestsKey: requests},
		"affinity":           a.authentikAffinity(component),
		"serviceAccountName": a.ServiceAccount,
	}

	if specs.StartupTimeout > 0 {
		values["startupProbe"] = map[string]int{timeoutSecondsKey: specs.StartupTimeout}
	}

	if specs.LivenessTimeout != 0 && specs.LivenessFailures != 0 {
		values["livenessProbe"] = map[string]int{
			timeoutSecondsKey: specs.LivenessTimeout, "failureThreshold": specs.LivenessFailures,
		}
	}

	return values
}

func (a authentikWorkload) resources() (map[string]string, map[string]string) {
	return map[string]string{memoryKey: a.MemoryLimit, "ephemeral-storage": a.StorageLimit},
		map[string]string{cpuKey: a.CPU, memoryKey: a.Memory, "ephemeral-storage": a.Storage}
}

func (a *authentikSettings) authentikAffinity(component string) map[string]any {
	return map[string]any{
		"nodeAffinity": map[string]any{
			"preferredDuringSchedulingIgnoredDuringExecution": []map[string]any{
				{
					"weight": authentikPlacementWeight,
					"preference": map[string]any{"matchExpressions": []map[string]any{{
						keyKey: hostnameLabel, operatorKey: "In", "values": a.PreferredNodes,
					}}},
				},
			},
		},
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
}
