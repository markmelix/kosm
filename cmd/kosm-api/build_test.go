package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/buildcontext"
)

func TestBuildArtifact(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	digest := "sha256:" + strings.Repeat("a", 64)
	writeBuilder(t, bin, digest)

	var platform server
	platform.registry = "registry.example/kosm"
	platform.builds = make(chan struct{}, 1)

	request := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		"/v1/builds/demo",
		testBuildArchive(t),
	)
	request.SetPathValue("name", "demo")
	response := httptest.NewRecorder()

	platform.buildArtifact(response, request)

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

func TestPutRejectsInvalidImage(t *testing.T) {
	t.Parallel()

	var platform server
	platform.registry = "registry.example/kosm"

	for _, image := range []string{
		"registry.example/kosm/demo:latest",
		"registry.example/kosm/other@sha256:" + strings.Repeat("a", 64),
	} {
		request := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPut, "/v1/services/demo",
			strings.NewReader(`{"image":"`+image+`","port":8080}`),
		)
		request.SetPathValue("name", "demo")
		response := httptest.NewRecorder()

		platform.put(response, request)

		if response.Code != http.StatusBadRequest {
			t.Fatalf("expected %q to be rejected, got HTTP %d", image, response.Code)
		}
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

func testBuildArchive(t *testing.T) io.Reader {
	t.Helper()

	source := t.TempDir()
	err := os.WriteFile(filepath.Join(source, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	err = buildcontext.Write(&archive, source)
	if err != nil {
		t.Fatal(err)
	}

	return &archive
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
