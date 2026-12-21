package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestPostgresAllowlist(t *testing.T) {
	t.Parallel()
	var platform server
	var spec api.Spec
	if !platform.allowed(spec) {
		t.Fatal("ordinary apps must not need a database provider")
	}

	spec.PostgresPaused = true
	if platform.allowed(spec) {
		t.Fatal("paused without a binding")
	}

	spec.PostgresPaused = false
	spec.Postgres = "preview-db"
	spec.Retention = api.Retain
	if platform.allowed(spec) {
		t.Fatal("PostgreSQL must default to off")
	}

	platform.clusters = []string{"preview-db"}
	if !platform.allowed(spec) {
		t.Fatal("rejected a configured cluster")
	}

	spec.Postgres = "production"
	if platform.allowed(spec) {
		t.Fatal("accepted an unlisted cluster")
	}

	req := httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/build?port=8080&postgres=production&retention=delete",
		strings.NewReader("not a build context"),
	)
	response := httptest.NewRecorder()
	platform.build(response, req)
	if response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "PostgreSQL") {
		t.Fatal("invalid target should be rejected before starting a build")
	}
}
