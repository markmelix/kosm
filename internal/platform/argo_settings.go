package platform

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

type argoSettings struct {
	ChartVersion    string                  `toml:"chart_version"`
	ChartSHA256     string                  `toml:"chart_sha256"`
	Host            string                  `toml:"host"`
	IngressClass    string                  `toml:"ingress_class"`
	TLSIssuer       string                  `toml:"tls_issuer"`
	IngressLabels   map[string]string       `toml:"ingress_labels"`
	TransportLabels map[string]string       `toml:"transport_labels"`
	DefaultNode     string                  `toml:"default_node"`
	SessionDuration string                  `toml:"session_duration"`
	MCP             bool                    `toml:"mcp"`
	APIAccounts     []string                `toml:"api_accounts"`
	RedisImage      string                  `toml:"redis_image"`
	OIDC            argoOIDC                `toml:"oidc"`
	Access          argoAccess              `toml:"access"`
	Workloads       map[string]argoWorkload `toml:"workloads"`
	Grafana         argoGrafana             `toml:"grafana_notifications"`
}

type argoOIDC struct {
	Provider        string `toml:"provider"`
	AutoClientID    bool   `toml:"-"`
	ClientID        string `toml:"client_id"`
	ClientSecretKey string `toml:"client_secret_key"`
}

type argoAccess struct {
	DefaultRole string     `toml:"default_role"`
	Groups      [][]string `toml:"groups"`
	Permissions [][]string `toml:"permissions"`
}

type argoWorkload struct {
	Node        string            `toml:"node"`
	Replicas    int               `toml:"replicas"`
	CPU         string            `toml:"cpu"`
	Memory      string            `toml:"memory"`
	MemoryLimit string            `toml:"memory_limit"`
	Env         map[string]string `toml:"env"`
}

type argoGrafana struct {
	AnnotationURL string `toml:"annotation_url"`
	Secret        string `toml:"secret"`
}

const (
	argoEnabledKey    = "enabled"
	argoNameKey       = "name"
	argoControllerKey = "controller"
)

func decodeArgoSetting(
	metadata *toml.MetaData,
	settings *argoSettings,
	name string,
	value toml.Primitive,
) (bool, error) {
	fields := map[string]any{
		hostKey:                 &settings.Host,
		"chart_version":         &settings.ChartVersion,
		"chart_sha256":          &settings.ChartSHA256,
		"ingress_class":         &settings.IngressClass,
		"tls_issuer":            &settings.TLSIssuer,
		"ingress_labels":        &settings.IngressLabels,
		"transport_labels":      &settings.TransportLabels,
		"default_node":          &settings.DefaultNode,
		"session_duration":      &settings.SessionDuration,
		"mcp":                   &settings.MCP,
		"api_accounts":          &settings.APIAccounts,
		"redis_image":           &settings.RedisImage,
		"oidc":                  &settings.OIDC,
		"access":                &settings.Access,
		"workloads":             &settings.Workloads,
		"grafana_notifications": &settings.Grafana,
	}
	field, ok := fields[name]
	if !ok {
		return false, nil
	}

	err := metadata.PrimitiveDecode(value, field)
	if err != nil {
		return true, fmt.Errorf("decode Argo CD setting: %w", err)
	}

	return true, nil
}

func (a argoSettings) helmValues(authentikURL string) (map[string]any, error) {
	values := make(map[string]any)
	workloadNames := map[string]string{
		"application-set": "applicationSet",
		argoControllerKey: argoControllerKey,
		"notifications":   "notifications",
		redisKey:          redisKey,
		"repository":      "repoServer",
		serverKey:         serverKey,
	}
	for name, workload := range a.Workloads {
		key := workloadNames[name]
		if key == "" {
			return nil, fmt.Errorf("%w: argo-cd.workloads.%s", errUnknownField, name)
		}

		values[key] = workload.helmValues()
	}

	if a.DefaultNode != "" {
		values["global"] = map[string]any{
			nodeSelectorKey: map[string]string{hostnameLabel: a.DefaultNode},
		}
	}

	a.configureArgoEndpoint(values)

	err := a.configureArgoAuth(values, authentikURL)
	if err != nil {
		return nil, err
	}

	a.configureArgoAddons(values)

	return values, nil
}

func (a argoSettings) configureArgoEndpoint(values map[string]any) {
	if a.Host == "" {
		return
	}

	server := argoMap(values, serverKey)
	ingress := map[string]any{
		argoControllerKey: "generic", argoEnabledKey: true, "hostname": a.Host,
		"ingressClassName": a.IngressClass, tlsKey: a.TLSIssuer != "",
	}
	if len(a.IngressLabels) != 0 {
		ingress[labelsKey] = a.IngressLabels
	}

	if a.TLSIssuer != "" {
		ingress[annotationsKey] = map[string]string{issuerAnnotation: a.TLSIssuer}
	}

	server[ingressKey] = ingress

	if a.IngressClass == traefikClass && a.TLSIssuer != "" {
		server["service"] = map[string]any{
			typeKey: "ClusterIP",
			annotationsKey: map[string]string{
				"traefik.ingress.kubernetes.io/service.serversscheme":    httpsScheme,
				"traefik.ingress.kubernetes.io/service.serverstransport": "argocd-argocd-verified-tls@kubernetescrd",
			},
		}
		values["extraObjects"] = []any{verifiedArgoTransport(a.Host, a.TransportLabels)}
	}
}

func verifiedArgoTransport(host string, extraLabels map[string]string) map[string]any {
	labels := map[string]string{"app.kubernetes.io/managed-by": "Helm"}
	maps.Copy(labels, extraLabels)

	return map[string]any{
		apiVersionKey: "traefik.io/v1alpha1",
		kindKey:       "ServersTransport",
		metadataKey: map[string]any{
			argoNameKey: "argocd-verified-tls", namespaceKey: argoNamespace,
			labelsKey: labels,
			annotationsKey: map[string]string{
				"meta.helm.sh/release-name":      argoCD,
				"meta.helm.sh/release-namespace": argoNamespace,
			},
		},
		"spec": map[string]any{"serverName": host, "insecureSkipVerify": false},
	}
}

func (a argoSettings) configureArgoAuth(values map[string]any, authentikURL string) error {
	config := make(map[string]any)
	if a.Host != "" {
		config["url"] = "https://" + a.Host
	}

	if a.SessionDuration != "" {
		config["users.session.duration"] = a.SessionDuration
	}

	if a.MCP || a.Access.requiresMCP() {
		config["accounts.mcp"] = "apiKey"
	}

	for _, account := range a.APIAccounts {
		config["accounts."+account] = "apiKey"
	}

	if a.OIDC.Provider != "" {
		oidc, err := a.OIDC.config(authentikURL)
		if err != nil {
			return err
		}

		config["oidc.config"] = oidc
		values["dex"] = map[string]any{argoEnabledKey: false}
	}

	if len(config) != 0 {
		argoMap(values, "configs")["cm"] = config
		argoMap(values, "configs")["params"] = map[string]bool{"server.insecure": false}
	}

	if a.Access.DefaultRole != "" {
		argoMap(values, "configs")["rbac"] = a.Access.helmValues()
	}

	return nil
}

func (a *argoOIDC) defaultAuthentik() {
	if a.Provider == "" {
		a.Provider = authentikComponent
	}

	if a.ClientID == "" {
		a.ClientID = argoCD
		a.AutoClientID = true
	}

	if a.ClientSecretKey == "" {
		a.ClientSecretKey = "oidc.authentik.clientSecret"
	}
}

func (a *argoOIDC) config(authentikURL string) (string, error) {
	if a.Provider != authentikComponent || authentikURL == "" || a.ClientID == "" ||
		a.ClientSecretKey == "" {
		return "", fmt.Errorf(
			"%w: OIDC requires an enabled Authentik URL, client ID and Secret key",
			errInvalidModule,
		)
	}

	return fmt.Sprintf(
		"name: Authentik\nissuer: %q\nclientID: %q\nclientSecret: %q\n"+
			"requestedScopes: [openid, profile, email, groups, offline_access]\n"+
			"refreshTokenThreshold: 60s\nrequestedIDTokenClaims:\n  groups:\n    essential: true\n",
		strings.TrimRight(
			authentikURL,
			"/",
		)+"/application/o/argocd/",
		a.ClientID,
		"$"+a.ClientSecretKey,
	), nil
}

func (a argoAccess) requiresMCP() bool {
	for _, grant := range a.Permissions {
		if len(grant) != 0 && grant[0] == "mcp" {
			return true
		}
	}

	return false
}

func (a argoAccess) helmValues() map[string]any {
	var policy strings.Builder
	for _, group := range a.Groups {
		policy.WriteString("g, " + strings.Join(group, ", ") + "\n")
	}

	for _, permission := range a.Permissions {
		policy.WriteString("p, " + strings.Join(permission, ", ") + "\n")
	}

	return map[string]any{
		"policy.default": a.DefaultRole,
		"policy.csv":     policy.String(),
		"scopes":         "[groups]",
	}
}

func (a argoSettings) configureArgoAddons(values map[string]any) {
	if a.RedisImage != "" {
		image := map[string]string{"repository": a.RedisImage}
		if colon := strings.LastIndex(
			a.RedisImage,
			":",
		); colon > strings.LastIndex(
			a.RedisImage,
			"/",
		) {
			image["repository"] = a.RedisImage[:colon]
			image[tagKey] = a.RedisImage[colon+1:]
		}

		argoMap(values, redisKey)[imageKey] = image
		values["redis-ha"] = map[string]any{argoEnabledKey: false}
	}

	if a.Grafana.AnnotationURL != "" {
		a.Grafana.configure(argoMap(values, "notifications"), a.Host)
	}
}

func (w argoWorkload) helmValues() map[string]any {
	values := make(map[string]any)
	if w.Replicas != 0 {
		values["replicas"] = w.Replicas
	}

	if w.Node != "" {
		values[nodeSelectorKey] = map[string]string{
			hostnameLabel:      w.Node,
			"kubernetes.io/os": "linux",
		}
	}

	requests := make(map[string]string)
	if w.CPU != "" {
		requests[cpuKey] = w.CPU
	}

	if w.Memory != "" {
		requests[memoryKey] = w.Memory
	}

	if len(requests) != 0 {
		argoMap(values, resourcesKey)[requestsKey] = requests
	}

	if w.MemoryLimit != "" {
		argoMap(values, resourcesKey)[limitsKey] = map[string]string{memoryKey: w.MemoryLimit}
	}

	if len(w.Env) != 0 {
		env := make([]map[string]string, 0, len(w.Env))
		for _, name := range slices.Sorted(maps.Keys(w.Env)) {
			env = append(env, map[string]string{argoNameKey: name, valueKey: w.Env[name]})
		}

		values["env"] = env
	}

	return values
}

func argoMap(values map[string]any, key string) map[string]any {
	if current, ok := values[key].(map[string]any); ok {
		return current
	}

	nested := make(map[string]any)
	values[key] = nested

	return nested
}
