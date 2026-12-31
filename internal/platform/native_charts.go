package platform

import (
	"fmt"
	"maps"

	"github.com/BurntSushi/toml"
)

const (
	harborComponent  = "harbor"
	rancherComponent = "rancher"
	rancherNamespace = "cattle-system"
	hostKey          = "host"
	redisKey         = "redis"
	hostnameLabel    = "kubernetes.io/hostname"
	issuerAnnotation = "cert-manager.io/cluster-issuer"
	annotationsKey   = "annotations"
	namespaceKey     = "namespace"
	labelsKey        = "labels"
	ingressKey       = "ingress"
	enabledLabel     = "true"
	imageKey         = "image"
	secretKey        = "secret"
	operatorKey      = "operator"
	limitsKey        = "limits"
	cpuKey           = "cpu"
	registryKey      = "registry"
	nodeSelectorKey  = "nodeSelector"
	tlsKey           = "tls"
	traefikClass     = "traefik"
	tagKey           = "tag"
	requestsKey      = "requests"
	resourcesKey     = "resources"
)

type harborSettings struct {
	podPlacement

	Ingress   ingressSettings `toml:"ingress"`
	Namespace string          `toml:"namespace"`
	Enabled   *bool           `toml:"enabled"`
	Host      string          `toml:"host"`
	Version   string          `toml:"version"`

	Bootstrap string `toml:"bootstrap_secret"`
	OIDC      string `toml:"oidc_secret"`

	Database  databaseBinding           `toml:"database"`
	Storage   harborStorage             `toml:"storage"`
	Workloads map[string]harborWorkload `toml:"workloads"`
}

type harborStorage struct {
	Class    string `toml:"class"`
	Database string `toml:"database"`
	Redis    string `toml:"redis"`
	Registry string `toml:"registry"`
}

type harborWorkload struct {
	workloadResources
	podPlacement

	Digest string `toml:"digest"`
}

type rancherSettings struct {
	workloadResources
	podPlacement

	Probes  workloadProbes `toml:"probes"`
	Enabled *bool          `toml:"enabled"`
	Host    string         `toml:"host"`

	Version     string `toml:"version"`
	ImageDigest string `toml:"image_digest"`
	HelperImage string `toml:"helper_image"`

	ACMEEmail string `toml:"acme_email"`
}

func (s *stack) decodeNativeChart(
	metadata *toml.MetaData,
	instance, moduleType string,
	table toml.Primitive,
) error {
	if moduleType == harborComponent {
		return s.decodeHarbor(metadata, instance, table)
	}

	var config rancherSettings
	err := metadata.PrimitiveDecode(table, &config)
	if err != nil {
		return fmt.Errorf("decode Rancher: %w", err)
	}

	if config.Enabled != nil && !*config.Enabled {
		return nil
	}

	err = s.checkSingleton(rancherComponent)
	if err != nil {
		return err
	}

	err = config.validate()
	if err != nil {
		return err
	}

	s.appendNativeChart(
		instance,
		rancherComponent,
		"charts/rancher",
		rancherNamespace,
		config.helmValues(),
		true,
	)

	return nil
}

func (s *stack) decodeHarbor(metadata *toml.MetaData, instance string, table toml.Primitive) error {
	var config harborSettings
	err := metadata.PrimitiveDecode(table, &config)
	if err != nil {
		return fmt.Errorf("decode Harbor: %w", err)
	}

	if config.Enabled != nil && !*config.Enabled {
		return nil
	}

	if config.Namespace == "" {
		config.Namespace = instance
	}

	err = s.resolveDatabase(&config.Database)
	if err != nil {
		return err
	}

	config.Ingress = config.Ingress.withDefaults(s.Defaults.Ingress)
	for name, workload := range config.Workloads {
		if harborRegistryContainer(name) &&
			(workload.Node != "" || len(workload.PreferredNodes) > 0) {
			return fmt.Errorf(
				"%w: %s shares the registry pod placement; configure the Harbor instance",
				errInvalidModule,
				name,
			)
		}

		err = workload.validate()
		if err != nil {
			return err
		}
	}

	s.appendNativeChart(
		instance,
		instance,
		"charts/harbor",
		config.Namespace,
		config.helmValues(),
		true,
	)

	return nil
}

func (s *stack) appendNativeChart(
	instance, name, chart, namespace string,
	settings map[string]any,
	skipHooks bool,
) {
	var component module
	component.Name = name
	component.Instance = instance
	component.Chart = chart
	component.Namespace = namespace
	component.ChartSettings = settings
	component.SkipHooks = skipHooks
	s.Modules = append(s.Modules, component)
}

func (h harborSettings) helmValues() map[string]any {
	values := map[string]any{
		"externallyManagedRuntimeSecrets": true,
		"existingSecretAdminPassword":     h.Bootstrap,
		"existingSecretSecretKey":         h.Bootstrap,
		"externalURL":                     "https://" + h.Host,
		"metrics":                         map[string]bool{argoEnabledKey: false},
		"updateStrategy":                  map[string]string{typeKey: "Recreate"},
		"persistence":                     h.Storage.helmValues(),
		"expose":                          h.ingress(),
		databaseKey:                       h.Database.helmValues(),
	}

	for name, workload := range h.Workloads {
		component := h.workload(name, workload)
		switch name {
		case redisKey:
			values[name] = map[string]any{"internal": component}
		case registryKey, registryControllerKey:
			key := name
			if name == registryControllerKey {
				key = "controller"
			}

			argoMap(values, registryKey)[key] = component
			configurePlacement(argoMap(values, registryKey), h.podPlacement)
		default:
			values[name] = component
		}
	}

	if h.OIDC != "" {
		argoMap(values, "core")["extraEnvVars"] = []map[string]any{{
			argoNameKey: "CONFIG_OVERWRITE_JSON",
			"valueFrom": map[string]any{"secretKeyRef": map[string]string{
				argoNameKey: h.OIDC, keyKey: "config-json",
			}},
		}}
	}

	maps.Copy(
		argoMap(values, "jobservice"),
		map[string]any{"jobLoggers": []string{"stdout"}, "maxJobWorkers": harborJobWorkers},
	)
	argoMap(values, "trivy")[argoEnabledKey] = true

	return values
}

const (
	databaseKey      = "database"
	harborJobWorkers = 2
)

func (h harborSettings) workload(name string, spec harborWorkload) map[string]any {
	if name != "trivy" {
		if spec.EphemeralStorage == "" {
			spec.EphemeralStorage = "64Mi"
		}

		if spec.EphemeralStorageLimit == "" {
			spec.EphemeralStorageLimit = "1Gi"
		}
	}

	result := map[string]any{
		imageKey:     map[string]string{tagKey: imageVersion("v"+h.Version, spec.Digest)},
		resourcesKey: spec.values(),
	}
	if !harborRegistryContainer(name) {
		placement := spec.podPlacement
		if placement.Node == "" {
			placement.Node = h.Node
		}

		if placement.PreferredNodes == nil {
			placement.PreferredNodes = h.PreferredNodes
		}

		configurePlacement(result, placement)
	}

	return result
}

const registryControllerKey = "registry-controller"

func harborRegistryContainer(name string) bool {
	return name == registryKey || name == registryControllerKey
}

func (h harborSettings) ingress() map[string]any {
	return map[string]any{
		typeKey: ingressKey,
		ingressKey: map[string]any{
			"className": h.Ingress.Class,
			"hosts":     map[string]string{"core": h.Host},
			labelsKey:   h.Ingress.Labels,
			annotationsKey: map[string]string{
				issuerAnnotation: h.Ingress.Issuer,
				"traefik.ingress.kubernetes.io/router.entrypoints": "websecure",
				"traefik.ingress.kubernetes.io/router.tls":         enabledLabel,
			},
		},
		tlsKey: map[string]any{
			"certSource": secretKey, argoEnabledKey: true,
			secretKey: map[string]string{secretNameKey: h.harborTLSSecret()},
		},
	}
}

func (h harborSettings) harborTLSSecret() string {
	if h.Ingress.TLSSecret != "" {
		return h.Ingress.TLSSecret
	}

	return "harbor-tls"
}

func (h harborStorage) helmValues() map[string]any {
	claims := make(map[string]any)
	for name, size := range map[string]string{databaseKey: h.Database, redisKey: h.Redis, registryKey: h.Registry} {
		claims[name] = map[string]string{"size": size, "storageClass": h.Class}
	}

	return map[string]any{
		argoEnabledKey:          true,
		"resourcePolicy":        "keep",
		"persistentVolumeClaim": claims,
	}
}

func (d databaseBinding) helmValues() map[string]any {
	return map[string]any{
		typeKey: "external", "maxOpenConns": d.MaxOpen, "maxIdleConns": d.MaxIdle,
		"external": map[string]string{
			hostKey:           d.Host,
			"port":            "5432",
			"username":        harborComponent,
			"coreDatabase":    registryKey,
			existingSecretKey: d.CredentialSecret,
			"sslmode":         "verify-full",
			"caConfigMap":     d.CASecret,
		},
	}
}

func (r rancherSettings) helmValues() map[string]any {
	hooks := map[string]any{imageKey: map[string]string{tagKey: r.HelperImage}}

	values := map[string]any{
		"features":          "continuous-delivery=false",
		"antiAffinity":      "preferred",
		"hostname":          r.Host,
		workloadReplicasKey: 1,
		imageKey:            map[string]string{tagKey: imageVersion("v"+r.Version, r.ImageDigest)},
		"preUpgrade":        hooks,
		"postDelete":        hooks,
		"extraNodeSelectorTerms": []map[string]any{{
			keyKey: hostnameLabel, operatorKey: "In", valuesKey: []string{r.Node},
		}},
		ingressKey: map[string]any{
			argoEnabledKey: false, tlsKey: map[string]string{"source": "letsEncrypt"},
		},
		"letsEncrypt": map[string]any{
			"email": r.ACMEEmail, ingressKey: map[string]string{"class": traefikClass},
		},
		"startupProbe": rancherStartupProbe(),
		resourcesKey:   r.values(),
		"extraEnv": []map[string]string{
			{argoNameKey: "SSL_CERT_FILE", valueKey: "/var/lib/ca-certificates/ca-bundle.pem"},
		},
	}
	r.Probes.apply(values)

	return values
}

func rancherStartupProbe() map[string]int {
	const (
		failures = 60
		period   = 10
		timeout  = 5
	)

	return map[string]int{
		"failureThreshold": failures,
		"periodSeconds":    period,
		timeoutSecondsKey:  timeout,
	}
}

func nodePlacement(node string) map[string]string {
	return map[string]string{hostnameLabel: node}
}

func imageVersion(version, digest string) string {
	if digest == "" {
		return version
	}

	return version + "@" + digest
}
