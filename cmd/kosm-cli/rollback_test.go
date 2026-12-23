package main

import (
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestRollbackWithoutDatabase(t *testing.T) {
	t.Parallel()
	var original, attempt api.Spec
	original.Image = "previous"
	attempt.Postgres = "test"
	attempt.Retention = api.Retain
	result := api.RollbackSpec(original, attempt)
	if result.Image != original.Image || !result.PostgresPaused ||
		result.Postgres != attempt.Postgres ||
		result.Retention != attempt.Retention {
		t.Fatal("rollback must bypass provisioning without losing cleanup information")
	}

	if api.RollbackSpec(attempt, result) != attempt {
		t.Fatal("expected provisioning to resume")
	}
}
