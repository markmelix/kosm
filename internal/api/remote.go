package api

const (
	DefaultEndpoint = "https://kosm.apps.socrat.alchemmist.xyz"
)

type LoginConfig struct {
	Issuer   string `json:"issuer"`
	ClientID string `json:"clientId"`
}

type ReleaseRequest struct {
	Spec
	ResourceVersion string `json:"resourceVersion,omitempty"`
}
