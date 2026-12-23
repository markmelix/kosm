package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/buildcontext"
)

const buildFailure = "Remote build failed. Ask the platform operator to check the builder"

var errBuildDigest = errors.New("builder returned an invalid image digest")

type buildStream struct {
	encoder  *json.Encoder
	response *http.ResponseController
}

func (s server) build(w http.ResponseWriter, r *http.Request) {
	port, err := strconv.Atoi(r.URL.Query().Get("port"))
	if err != nil || port < 1 || port > 65535 {
		http.Error(w, "Invalid service port", http.StatusBadRequest)

		return
	}

	spec := api.Spec{
		DomainRetirement: api.DomainRetirement{},
		Domain:           "",
		PostgresPaused:   false,
		Image:            "",
		Port:             port,
		Postgres:         r.URL.Query().Get("postgres"),
		Retention:        r.URL.Query().Get("retention"),
	}
	if !s.allowed(spec) {
		http.Error(w, "Invalid or unavailable PostgreSQL target", http.StatusBadRequest)

		return
	}

	s.withBuildContext(w, r, func(ctx context.Context, dir string) {
		image, err := s.buildImage(ctx, dir, r.PathValue("name"), io.Discard)
		if err != nil {
			log.Printf("Build for %s: %v", r.PathValue("name"), err)
			http.Error(w, buildFailure, http.StatusBadGateway)

			return
		}

		spec.Image = image
		s.apply(w, r, api.ReleaseRequest{Spec: spec, ResourceVersion: ""})
	})
}

func (s server) buildArtifact(w http.ResponseWriter, r *http.Request) {
	s.withBuildContext(w, r, func(ctx context.Context, dir string) {
		s.streamArtifact(ctx, w, dir, r.PathValue("name"))
	})
}

func (s server) streamArtifact(
	ctx context.Context,
	response http.ResponseWriter,
	dir, name string,
) {
	response.Header().Set("Content-Type", api.BuildStreamType)
	response.Header().Set("Cache-Control", "no-store")
	stream := buildStream{
		encoder:  json.NewEncoder(response),
		response: http.NewResponseController(response),
	}

	err := stream.response.Flush()
	if err != nil {
		return
	}

	image, err := s.buildImage(ctx, dir, name, &stream)
	if err != nil {
		log.Printf("Build for %s: %v", name, err)
		_ = stream.send(api.BuildError, buildFailure)

		return
	}

	_ = stream.send(api.BuildImage, image)
}

func (s server) withBuildContext(
	response http.ResponseWriter,
	request *http.Request,
	build func(context.Context, string),
) {
	const buildTimeout = 10 * time.Minute

	select {
	case s.builds <- struct{}{}:
		defer func() { <-s.builds }()
	default:
		http.Error(
			response,
			"A build is already running. Retry shortly",
			http.StatusTooManyRequests,
		)

		return
	}

	dir, err := os.MkdirTemp("", "kosm-build-")
	if err != nil {
		log.Print(err)
		http.Error(response, "Build storage is unavailable", http.StatusInternalServerError)

		return
	}

	defer func() { _ = os.RemoveAll(dir) }()

	ctx, cancel := context.WithTimeout(request.Context(), buildTimeout)
	defer cancel()

	if receiveBuildContext(response, request, filepath.Join(dir, "context")) {
		build(ctx, dir)
	}
}

func receiveBuildContext(response http.ResponseWriter, r *http.Request, source string) bool {
	_ = http.NewResponseController(response).SetReadDeadline(time.Now().Add(time.Minute))
	body := http.MaxBytesReader(response, r.Body, buildcontext.Limit)
	err := buildcontext.Extract(source, body)
	if err != nil {
		http.Error(response, "Invalid or oversized build context", http.StatusBadRequest)

		return false
	}

	_, err = io.Copy(io.Discard, body)
	if err != nil {
		http.Error(response, "Invalid or oversized build context", http.StatusBadRequest)

		return false
	}

	_, err = os.Stat(filepath.Join(source, "Dockerfile"))
	if err != nil {
		http.Error(response, "The build context requires a Dockerfile", http.StatusBadRequest)

		return false
	}

	return true
}

func (s server) buildImage(
	ctx context.Context,
	dir, name string,
	output io.Writer,
) (string, error) {
	repository := s.registry + "/" + name
	metadata := filepath.Join(dir, "metadata.json")
	command := s.buildCommand(ctx, filepath.Join(dir, "context"), repository, metadata)
	command.Stdout = output
	command.Stderr = output

	err := command.Run()
	if err != nil {
		return "", fmt.Errorf("build failed in BuildKit: %w", err)
	}

	image, err := builtImage(repository, metadata)
	if err != nil {
		return "", err
	}

	if !api.ValidImage(image, s.registry, name) {
		return "", errBuildDigest
	}

	return image, nil
}

func (s server) buildCommand(ctx context.Context, source, repository, metadata string) *exec.Cmd {
	var buildID [12]byte
	rand.Read(buildID[:])

	return exec.CommandContext( // #nosec G204 -- buildctl is fixed; options and their values are separate arguments.
		ctx,
		"buildctl",
		"--addr",
		s.builder,
		"--tlsservername",
		"kosm-buildkit",
		"--tlscacert",
		"/buildkit-tls/ca.crt",
		"--tlscert",
		"/buildkit-tls/tls.crt",
		"--tlskey",
		"/buildkit-tls/tls.key",
		"build",
		"--progress=plain",
		"--frontend",
		"dockerfile.v0",
		"--local",
		"context="+source,
		"--local",
		"dockerfile="+source,
		"--opt",
		"platform=linux/amd64",
		"--output",
		"type=image,name="+repository+":kosm-"+hex.EncodeToString(buildID[:])+",push=true",
		"--metadata-file",
		metadata,
	)
}

func builtImage(repository, metadata string) (string, error) {
	data, err := os.ReadFile(filepath.Clean(metadata))
	if err != nil {
		return "", fmt.Errorf("read build metadata: %w", err)
	}

	var result struct {
		Digest string `json:"containerimage.digest"`
	}
	err = json.Unmarshal(data, &result)
	if err != nil {
		return "", fmt.Errorf("decode build metadata: %w", err)
	}

	return repository + "@" + result.Digest, nil
}

func (stream *buildStream) Write(data []byte) (int, error) {
	written := 0

	for written < len(data) {
		end := min(written+api.BuildLogChunkSize, len(data))
		err := stream.send(api.BuildLog, string(data[written:end]))
		if err != nil {
			return written, err
		}

		written = end
	}

	return written, nil
}

func (stream *buildStream) send(kind, value string) error {
	err := stream.encoder.Encode(api.BuildEvent{Type: kind, Value: value})
	if err != nil {
		return fmt.Errorf("encode build event: %w", err)
	}

	err = stream.response.Flush()
	if err != nil {
		return fmt.Errorf("flush build event: %w", err)
	}

	return nil
}
