package api

const (
	BuildStreamType   = "application/x-ndjson"
	BuildLogChunkSize = 16 << 10
	MaxBuildEventSize = 128 << 10

	BuildLog     = "log"
	BuildImage   = "image"
	BuildError   = "error"
	BuildRelease = "release"
)

type BuildEvent struct {
	Service *Service `json:"service,omitempty"`
	Type    string   `json:"type"`
	Value   string   `json:"value"`
}
