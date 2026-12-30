package platform

import (
	"fmt"
	"maps"

	"github.com/BurntSushi/toml"
)

const (
	harborComponent    = "harbor"
	rancherComponent   = "rancher"
	rancherPublicEntry = "rancher-public-entry"
	rancherNamespace   = "cattle-system"
	hostKey            = "host"
	redisKey           = "redis"
	hostnameLabel      = "kubernetes.io/hostname"
	issuerAnnotation   = "cert-manager.io/cluster-issuer"
	annotationsKey     = "annotations"
	namespaceKey       = "namespace"
	labelsKey          = "labels"
	ingressKey         = "ingress"
	enabledLabel       = "true"
	imageKey           = "image"
	secretKey          = "secret"
	operatorKey        = "operator"
	limitsKey          = "limits"
	cpuKey             = "cpu"
	registryKey        = "registry"
	nodeSelectorKey    = "nodeSelector"
	tlsKey             = "tls"
	traefikClass       = "traefik"
	tagKey             = "tag"
	requestsKey        = "requests"
	resourcesKey       = "resources"
)

type harborSettings struct {
	Enabled       *bool                     `toml:"enabled"`
	Host          string                    `toml:"host"`
	Version       string                    `toml:"version"`
	Node          string                    `toml:"node"`
	Bootstrap     string                    `toml:"bootstrap_secret"`
	OIDC          string                    `toml:"oidc_secret"`
	TLSIssuer     string                    `toml:"tls_issuer"`
	IngressLabels map[string]string         `toml:"ingress_labels"`
	Database      harborDatabase            `toml:"database"`
	Storage       harborStorage             `toml:"storage"`
	Workloads     map[string]harborWorkload `toml:"workloads"`
}

type harborDatabase struct {
	Host    string `toml:"host"`
	Secret  string `toml:"secret"`
	CA      string `toml:"ca"`
	MaxOpen int    `toml:"max_open"`
	MaxIdle int    `toml:"max_idle"`
}

type harborStorage struct {
	Class    string `toml:"class"`
	Database string `toml:"database"`
	Redis    string `toml:"redis"`
	Registry string `toml:"registry"`
}

type harborWorkload struct {
	Digest      string `toml:"digest"`
	Node        string `toml:"node"`
	CPU         string `toml:"cpu"`
	CPULimit    string `toml:"cpu_limit"`
	Memory      string `toml:"memory"`
	MemoryLimit string `toml:"memory_limit"`
}

type rancherSettings struct {
	Enabled           *bool  `toml:"enabled"`
	Host              string `toml:"host"`
	Node              string `toml:"node"`
	Image             string `toml:"image"`
	HelperImage       string `toml:"helper_image"`
	TLSIssuer         string `toml:"tls_issuer"`
	ACMEEmail         string `toml:"acme_email"`
	ProxyImage        string `toml:"proxy_image"`
	ObserverGroup     string `toml:"observer_group"`
	PrivateEntranceIP string `toml:"private_entrance_ip"`
	Memory            string `toml:"memory"`
	MemoryLimit       string `toml:"memory_limit"`
	CPU               string `toml:"cpu"`
}

func (s *stack) decodeNativeChart(
	metadata *toml.MetaData,
	name string,
	table toml.Primitive,
) error {
	if name == harborComponent {
		var config harborSettings

		err := metadata.PrimitiveDecode(table, &config)
		if err != nil {
			return fmt.Errorf("decode Harbor: %w", err)
		}

		if config.Enabled == nil || *config.Enabled {
			s.appendNativeChart(
				harborComponent,
				"charts/harbor",
				harborComponent,
				config.helmValues(),
				true,
			)
		}

		return nil
	}

	var config rancherSettings

	err := metadata.PrimitiveDecode(table, &config)
	if err != nil {
		return fmt.Errorf("decode Rancher: %w", err)
	}

	if config.Enabled != nil && !*config.Enabled {
		return nil
	}

	s.appendNativeChart(
		rancherComponent,
		"charts/rancher",
		rancherNamespace,
		config.helmValues(),
		true,
	)
	if config.ProxyImage != "" {
		s.appendNativeChart(rancherPublicEntry, "deploy/platform/rancher/public-entry",
			rancherNamespace, config.publicEntryValues(), false)
		s.Modules[len(s.Modules)-1].ValuesFiles = []string{
			"deploy/platform/rancher/public-entry/alert-graphs.values.yaml",
		}
	}

	return nil
}

func (s *stack) appendNativeChart(
	name, chart, namespace string,
	settings map[string]any,
	skipHooks bool,
) {
	var component module
	component.Name = name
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
		case registryKey, "registry-controller":
			key := name
			if name == "registry-controller" {
				key = "controller"
			}

			maps.DeleteFunc(
				component,
				func(key string, _ any) bool { return key == nodeSelectorKey },
			)
			argoMap(values, registryKey)[key] = component
			argoMap(values, registryKey)[nodeSelectorKey] = nodePlacement(h.Node)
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
	requests := map[string]string{cpuKey: spec.CPU, memoryKey: spec.Memory}
	limits := map[string]string{memoryKey: spec.MemoryLimit}
	if name != "trivy" {
		requests["ephemeral-storage"] = "64Mi"
		limits["ephemeral-storage"] = "1Gi"
	}
	if spec.CPULimit != "" {
		limits[cpuKey] = spec.CPULimit
	}

	node := spec.Node
	if node == "" {
		node = h.Node
	}

	return map[string]any{
		imageKey:        map[string]string{tagKey: "v" + h.Version + "@" + spec.Digest},
		resourcesKey:    map[string]any{requestsKey: requests, limitsKey: limits},
		nodeSelectorKey: nodePlacement(node),
	}
}

func (h harborSettings) ingress() map[string]any {
	return map[string]any{
		typeKey: ingressKey,
		ingressKey: map[string]any{
			"className": traefikClass,
			"hosts":     map[string]string{"core": h.Host},
			labelsKey:   h.IngressLabels,
			annotationsKey: map[string]string{
				issuerAnnotation: h.TLSIssuer,
				"traefik.ingress.kubernetes.io/router.entrypoints": "websecure",
				"traefik.ingress.kubernetes.io/router.tls":         enabledLabel,
			},
		},
		tlsKey: map[string]any{
			"certSource": secretKey, argoEnabledKey: true,
			secretKey: map[string]string{secretNameKey: "harbor-tls"},
		},
	}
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

func (d harborDatabase) helmValues() map[string]any {
	return map[string]any{
		typeKey: "external", "maxOpenConns": d.MaxOpen, "maxIdleConns": d.MaxIdle,
		"external": map[string]string{
			hostKey:           d.Host,
			"port":            "5432",
			"username":        harborComponent,
			"coreDatabase":    registryKey,
			existingSecretKey: d.Secret,
			"sslmode":         "verify-full",
			"caConfigMap":     d.CA,
		},
	}
}

func (r rancherSettings) helmValues() map[string]any {
	hooks := map[string]any{imageKey: map[string]string{tagKey: r.HelperImage}}

	return map[string]any{
		"features":     "continuous-delivery=false",
		"antiAffinity": "preferred",
		"hostname":     r.Host,
		"replicas":     1,
		imageKey:       map[string]string{tagKey: r.Image},
		"preUpgrade":   hooks,
		"postDelete":   hooks,
		"extraNodeSelectorTerms": []map[string]any{{
			keyKey: hostnameLabel, operatorKey: "In", "values": []string{r.Node},
		}},
		ingressKey: map[string]any{
			argoEnabledKey: false, tlsKey: map[string]string{"source": "letsEncrypt"},
		},
		"letsEncrypt": map[string]any{
			"email": r.ACMEEmail, ingressKey: map[string]string{"class": traefikClass},
		},
		"startupProbe": rancherStartupProbe(),
		resourcesKey: map[string]any{
			requestsKey: map[string]string{cpuKey: r.CPU, memoryKey: r.Memory},
			limitsKey:   map[string]string{memoryKey: r.MemoryLimit},
		},
		"extraEnv": []map[string]string{
			{argoNameKey: "SSL_CERT_FILE", valueKey: "/var/lib/ca-certificates/ca-bundle.pem"},
		},
	}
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

func (r rancherSettings) publicEntryValues() map[string]any {
	const httpPort = 80

	return map[string]any{
		"issuer": r.TLSIssuer,
		"routes": []map[string]any{
			{
				argoNameKey:     rancherComponent,
				hostKey:         r.Host,
				namespaceKey:    rancherNamespace,
				"service":       "public-web-rancher-proxy",
				"port":          httpPort,
				"authorization": "rancher-native",
			},
		},
		"rancherPolicyProxy": map[string]any{argoEnabledKey: true, imageKey: r.ProxyImage},
		"observerAccess": map[string]any{
			argoEnabledKey: r.ObserverGroup != "", "privateEntranceServiceIP": r.PrivateEntranceIP,
			"group": r.ObserverGroup, "cluster": "local",
		},
	}
}

func nodePlacement(node string) map[string]string {
	return map[string]string{hostnameLabel: node}
}
