package platform

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/api/resource"
)

var (
	errResourceQuantity = errors.New(
		"expected a nonnegative Kubernetes resource quantity with request at most limit",
	)
	errDatabaseBinding = errors.New(
		"database binding requires a known connection and consumer credential reference",
	)
)

type workloadResources struct {
	CPU                   string `toml:"cpu"`
	CPULimit              string `toml:"cpu_limit"`
	Memory                string `toml:"memory"`
	MemoryLimit           string `toml:"memory_limit"`
	EphemeralStorage      string `toml:"ephemeral_storage"`
	EphemeralStorageLimit string `toml:"ephemeral_storage_limit"`
}

type podPlacement struct {
	Node           string   `toml:"node"`
	PreferredNodes []string `toml:"preferred_nodes"`
}

type ingressSettings struct {
	Class      string            `toml:"class"`
	Issuer     string            `toml:"issuer"`
	TLSSecret  string            `toml:"tls_secret"`
	Labels     map[string]string `toml:"labels"`
	PreferNode bool              `toml:"prefer_node"`
}

type stackDefaults struct {
	Ingress ingressSettings `toml:"ingress"`
}

type databaseConnection struct {
	Host     string `toml:"host"`
	CASecret string `toml:"ca_secret"`
}

type databaseBinding struct {
	Connection       string `toml:"connection"`
	CredentialSecret string `toml:"credential_secret"`
	CAMount          string `toml:"ca_mount"`
	MaxOpen          int    `toml:"max_open"`
	MaxIdle          int    `toml:"max_idle"`
	Host             string `toml:"-"`
	CASecret         string `toml:"-"`
}

type rolloutSettings struct {
	MaxUnavailable *int `toml:"max_unavailable"`
	MaxSurge       *int `toml:"max_surge"`
}

type workloadProbes struct {
	Startup   probe `toml:"startup"`
	Readiness probe `toml:"readiness"`
	Liveness  probe `toml:"liveness"`
}

type probe struct {
	TimeoutSeconds   int `toml:"timeout_seconds"`
	PeriodSeconds    int `toml:"period_seconds"`
	FailureThreshold int `toml:"failure_threshold"`
}

const (
	valuesKey           = "values"
	placementWeight     = 80
	ephemeralStorageKey = "ephemeral-storage"
	rollingUpdateKey    = "rollingUpdate"
	maxUnavailableKey   = "maxUnavailable"
	maxSurgeKey         = "maxSurge"
	startupProbeKey     = "startupProbe"
	readinessProbeKey   = "readinessProbe"
	livenessProbeKey    = "livenessProbe"
	failureThresholdKey = "failureThreshold"
	periodSecondsKey    = "periodSeconds"
)

func (r workloadResources) values() map[string]any {
	result := make(map[string]any)
	requests := resourceValues(r.CPU, r.Memory, r.EphemeralStorage)
	limits := resourceValues(r.CPULimit, r.MemoryLimit, r.EphemeralStorageLimit)
	if len(requests) > 0 {
		result[requestsKey] = requests
	}

	if len(limits) > 0 {
		result[limitsKey] = limits
	}

	return result
}

func resourceValues(cpu, memory, storage string) map[string]string {
	values := make(map[string]string)
	for name, value := range map[string]string{cpuKey: cpu, memoryKey: memory, ephemeralStorageKey: storage} {
		if value != "" {
			values[name] = value
		}
	}

	return values
}

func (r workloadResources) validate() error {
	quantities := map[string][2]string{
		cpuKey:              {r.CPU, r.CPULimit},
		memoryKey:           {r.Memory, r.MemoryLimit},
		ephemeralStorageKey: {r.EphemeralStorage, r.EphemeralStorageLimit},
	}
	for _, name := range slices.Sorted(maps.Keys(quantities)) {
		pair := quantities[name]
		if !validQuantityPair(pair[0], pair[1]) {
			return fmt.Errorf("%w: %s", errResourceQuantity, name)
		}
	}

	return nil
}

func validQuantityPair(request, limit string) bool {
	requested, err := resource.ParseQuantity(request)
	if request != "" && (err != nil || requested.Sign() < 0) {
		return false
	}

	maximum, err := resource.ParseQuantity(limit)
	if limit != "" && (err != nil || maximum.Sign() < 0) {
		return false
	}

	return request == "" || limit == "" || requested.Cmp(maximum) <= 0
}

func (settings ingressSettings) withDefaults(defaults ingressSettings) ingressSettings {
	if settings.Class == "" {
		settings.Class = defaults.Class
	}

	if settings.Issuer == "" {
		settings.Issuer = defaults.Issuer
	}

	return settings
}

func (s *stack) resolveDatabase(binding *databaseBinding) error {
	if binding.Connection == "" {
		if binding.CredentialSecret == "" {
			return nil
		}

		return errDatabaseBinding
	}

	connection, exists := s.Connections[binding.Connection]
	if !exists || connection.Host == "" || connection.CASecret == "" ||
		binding.CredentialSecret == "" {
		return errDatabaseBinding
	}

	binding.Host = connection.Host
	binding.CASecret = connection.CASecret

	return nil
}

func (probes workloadProbes) apply(values map[string]any) {
	for name, settings := range map[string]probe{
		startupProbeKey: probes.Startup, readinessProbeKey: probes.Readiness, livenessProbeKey: probes.Liveness,
	} {
		if settings == (probe{}) {
			continue
		}

		values[name] = settings.values()
	}
}

func (p probe) values() map[string]int {
	result := make(map[string]int)
	for name, value := range map[string]int{
		timeoutSecondsKey: p.TimeoutSeconds, periodSecondsKey: p.PeriodSeconds, failureThresholdKey: p.FailureThreshold,
	} {
		if value > 0 {
			result[name] = value
		}
	}

	return result
}

func configurePlacement(values map[string]any, placement podPlacement) {
	if placement.Node != "" {
		values[nodeSelectorKey] = nodePlacement(placement.Node)
	}

	if len(placement.PreferredNodes) > 0 {
		values["affinity"] = map[string]any{
			"nodeAffinity": map[string]any{
				"preferredDuringSchedulingIgnoredDuringExecution": []map[string]any{{
					"weight": placementWeight,
					"preference": map[string]any{"matchExpressions": []map[string]any{
						{
							keyKey:      hostnameLabel,
							operatorKey: "In",
							"values":    placement.PreferredNodes,
						},
					}},
				}},
			},
		}
	}
}

func (settings rolloutSettings) values() map[string]any {
	if settings.MaxUnavailable == nil && settings.MaxSurge == nil {
		return nil
	}

	limits := make(map[string]int)
	if settings.MaxUnavailable != nil {
		limits[maxUnavailableKey] = *settings.MaxUnavailable
	}

	if settings.MaxSurge != nil {
		limits[maxSurgeKey] = *settings.MaxSurge
	}

	return map[string]any{typeKey: "RollingUpdate", rollingUpdateKey: limits}
}
