package postgres_test

import (
	"fmt"
	"os"
	"path/filepath"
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

func TestIsolationRequired(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "config.json")
	const config = `{"test":{"namespace":"databases","host":"writer","port":5432,
 "systemId":"1234","user":"test","password":"unused","key":"01234567890123456789012345678901","caFile":"%s"}}`
	err := os.WriteFile(file, fmt.Appendf(nil, config, file), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = postgres.Load(file, "preview", nil)
	if err == nil {
		t.Fatal("accepted unverified isolation policy")
	}
}
