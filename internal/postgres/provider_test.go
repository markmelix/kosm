package postgres_test

import (
	"testing"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/postgres"
)

func TestDisabledProvider(t *testing.T) {
	t.Parallel()
	provider, err := postgres.Load("", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	service := preview("one", api.Retain)
	_, err = provider.Ensure(service)
	if err == nil {
		t.Fatal("unconfigured provider accepted provisioning")
	}
	_, err = provider.Remove(service)
	if err == nil {
		t.Fatal("unconfigured provider accepted cleanup")
	}
}
