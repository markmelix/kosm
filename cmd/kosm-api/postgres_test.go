package main

import (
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
}
