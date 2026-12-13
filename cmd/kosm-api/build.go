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

	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(time.Minute))
	source := filepath.Join(dir, "context")
	body := http.MaxBytesReader(w, r.Body, buildcontext.Limit)
	if err := buildcontext.Extract(source, body); err != nil {
		http.Error(w, "Invalid or oversized build context", http.StatusBadRequest)
		return
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		http.Error(w, "Invalid or oversized build context", http.StatusBadRequest)
		return
	}
	if _, err := os.Stat(filepath.Join(source, "Dockerfile")); err != nil {
		http.Error(w, "The build context requires a Dockerfile", http.StatusBadRequest)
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
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("BuildKit failed: %w", err)
	}

	data, err := os.ReadFile(metadata)
	if err != nil {
		return "", err
	}
	var result struct {
		Digest string `json:"containerimage.digest"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", err
	}
	return repository + "@" + result.Digest, nil
}
