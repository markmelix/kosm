package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPostgresManifest(t *testing.T) {
	t.Parallel()
	const base = `[service]
name="hello"
port=8080
`
	const enabled = `[postgres]
enabled=true
cluster="test-db"
`
	cases := []struct {
		section, cluster, policy string
		valid                    bool
	}{
		{"", "", "", true},
		{enabled, "test-db", "retain", true},
		{enabled + `retention="delete"`, "test-db", "delete", true},
		{enabled + `retention="remove"`, "", "", false},
		{"[postgres]\nenabled=true", "", "", false},
		{enabled + `url_env="DSN"`, "", "", false},
	}

	for _, scenario := range cases {
		file := filepath.Join(t.TempDir(), "kosm.toml")
		err := os.WriteFile(file, []byte(base+scenario.section), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		config, err := parseManifest(file)
		if (err == nil) != scenario.valid {
			t.Fatalf("unexpected result for %q: %v", scenario.section, err)
		}

		if scenario.valid &&
			(config.Postgres.Cluster != scenario.cluster || config.Postgres.Retention != scenario.policy) {
			t.Fatalf("incorrect binding for %q", scenario.section)
		}
	}
}

func TestLegacyManifestVersion(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "kosm.toml")
	err := os.WriteFile(file, []byte(`version = 1
[service]
name = "hello"
port = 8080
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = parseManifest(file)
	if err != nil {
		t.Fatal(err)
	}
}
