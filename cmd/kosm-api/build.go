package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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

func (s server) build(w http.ResponseWriter, r *http.Request) {
	port, err := strconv.Atoi(r.URL.Query().Get("port"))
	if err != nil || port < 1 || port > 65535 {
		http.Error(w, "Invalid service port", http.StatusBadRequest)

		return
	}

	spec := api.Spec{
		PostgresPaused: false,
		Image:          "",
		Port:           port,
		Postgres:       r.URL.Query().Get("postgres"),
		Retention:      r.URL.Query().Get("retention"),
	}
	if !s.allowed(spec) {
		http.Error(w, "Invalid or unavailable PostgreSQL target", http.StatusBadRequest)

		return
	}

	select {
	case s.builds <- struct{}{}:
		defer func() { <-s.builds }()
	default:
		http.Error(w, "A build is already running. Retry shortly", http.StatusTooManyRequests)

		return
	}

	dir, err := os.MkdirTemp("", "kosm-build-")
	if err != nil {
		log.Print(err)
		http.Error(w, "Build storage is unavailable", http.StatusInternalServerError)

		return
	}

	defer os.RemoveAll(dir)

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	source := filepath.Join(dir, "context")
	if !receiveBuildContext(w, r, source) {
		return
	}

	repository := s.registry + "/" + r.PathValue("name")
	image, err := s.buildImage(ctx, dir, source, repository)
	if err != nil {
		log.Printf("Build for %s: %v", r.PathValue("name"), err)
		http.Error(
			w,
			"Remote build failed. Ask the platform operator to check the builder",
			http.StatusBadGateway,
		)

		return
	}

	spec.Image = image
	s.apply(w, r, api.ReleaseRequest{Spec: spec, ResourceVersion: ""})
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

func (s server) buildImage(ctx context.Context, dir, source, repository string) (string, error) {
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}

	metadata := filepath.Join(dir, "metadata.json")
	command := exec.CommandContext( // #nosec G204 -- buildctl is fixed; options and their values are separate arguments.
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
		"--frontend",
		"dockerfile.v0",
		"--local",
		"context="+source,
		"--local",
		"dockerfile="+source,
		"--opt",
		"platform=linux/amd64",
		"--output",
		"type=image,name="+repository+":kosm-"+hex.EncodeToString(id[:])+",push=true",
		"--metadata-file",
		metadata,
	)
	err := command.Run()
	if err != nil {
		return "", fmt.Errorf("build failed in BuildKit: %w", err)
	}

	return builtImage(repository, metadata)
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
