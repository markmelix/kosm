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

	"github.com/markmelix/kosm/internal/api"
)

const buildFailure = "Remote build failed. Ask the platform operator to check the builder"

var errBuildDigest = errors.New("builder returned an invalid image digest")

type buildStream struct {
	encoder  *json.Encoder
	response *http.ResponseController
}

func streamArtifact(
	response http.ResponseWriter,
	name string,
	build func(io.Writer) (string, error),
) {
	stream, err := startBuildStream(response)
	if err != nil {
		return
	}

	image, err := build(stream)
	if err != nil {
		log.Printf("Build for %s: %v", name, err)
		_ = stream.send(api.BuildError, buildFailure)

		return
	}

	_ = stream.send(api.BuildImage, image)
}

func startBuildStream(response http.ResponseWriter) (*buildStream, error) {
	response.Header().Set("Content-Type", api.BuildStreamType)
	response.Header().Set("Cache-Control", "no-store")
	stream := buildStream{
		encoder:  json.NewEncoder(response),
		response: http.NewResponseController(response),
	}

	err := stream.response.Flush()
	if err != nil {
		return nil, fmt.Errorf("start build stream: %w", err)
	}

	return &stream, nil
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
	return stream.sendEvent(api.BuildEvent{Type: kind, Value: value, Service: nil})
}

func (stream *buildStream) sendEvent(event api.BuildEvent) error {
	err := stream.encoder.Encode(event)
	if err != nil {
		return fmt.Errorf("encode build event: %w", err)
	}

	err = stream.response.Flush()
	if err != nil {
		return fmt.Errorf("flush build event: %w", err)
	}

	return nil
}
