package api

const (
	BuildStreamType   = "application/x-ndjson"
	BuildLogChunkSize = 16 << 10
	MaxBuildEventSize = 128 << 10

	BuildLog   = "log"
	BuildImage = "image"
	BuildError = "error"
)

type BuildEvent struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}
