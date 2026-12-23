package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestBuildArtifact(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	digest := "sha256:" + strings.Repeat("a", 64)
	writeBuilder(t, bin, digest)

	var platform server
	platform.registry = "registry.example/kosm"
	platform.builds = make(chan struct{}, 1)

	dir := t.TempDir()
	err := os.Mkdir(filepath.Join(dir, "context"), 0o700)
	if err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	streamArtifact(response, "demo", func(output io.Writer) (string, error) {
		return platform.buildImage(t.Context(), dir, "demo", output)
	})

	if response.Code != http.StatusOK ||
		response.Header().Get("Content-Type") != api.BuildStreamType {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body)
	}

	logs, result := readTestBuildEvents(t, response.Body)
	if !strings.Contains(logs, "test build progress") ||
		result.Type != api.BuildImage || result.Value != platform.registry+"/demo@"+digest {
		t.Fatalf("unexpected build events: logs=%q result=%+v", logs, result)
	}
}

func TestGitBuildRejectsUploadedContext(t *testing.T) {
	t.Parallel()

	var platform server
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/builds/demo",
		strings.NewReader("uncommitted source"))
	request.SetPathValue("name", "demo")
	response := httptest.NewRecorder()

	platform.buildArtifact(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected uploaded source to be rejected, got HTTP %d", response.Code)
	}
}

func writeBuilder(t *testing.T, dir, digest string) {
	t.Helper()

	script := `#!/bin/sh
set -eu
while [ "$1" != "--metadata-file" ]; do shift; done
printf '%s\n' 'test build progress' >&2
printf '%s\n' '{"containerimage.digest":"` + digest + `"}' > "$2"
`
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = root.Close() }()

	file, err := root.Create("buildctl")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = file.Close() }()

	_, err = io.WriteString(file, script)
	if err != nil {
		t.Fatal(err)
	}

	err = file.Chmod(0o700)
	if err != nil {
		t.Fatal(err)
	}
}

func readTestBuildEvents(t *testing.T, body io.Reader) (string, api.BuildEvent) {
	t.Helper()

	decoder := json.NewDecoder(body)
	var logs strings.Builder

	for {
		var event api.BuildEvent
		err := decoder.Decode(&event)
		if err != nil {
			t.Fatal(err)
		}

		if event.Type != api.BuildLog {
			return logs.String(), event
		}

		logs.WriteString(event.Value)
	}
}
