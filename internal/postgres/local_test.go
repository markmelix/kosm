package postgres_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
	"github.com/markmelix/kosm/internal/postgres"
)

type fixture struct {
	test     *testing.T
	records  map[string][]byte
	bindings map[string]string
}

func TestPreviewRoles(t *testing.T) {
	t.Parallel()
	file := os.Getenv("KOSM_LOCAL_TEST_CONFIG")
	if file == "" {
		t.Skip("run scripts/test-postgres.sh for a disposable PostgreSQL instance")
	}
	cluster := &fixture{test: t, records: map[string][]byte{}, bindings: map[string]string{}}
	provider, err := postgres.Load(file, "preview", cluster)
	if err != nil {
		t.Fatal(err)
	}
	first := preview("one", "delete")
	second := preview("two", api.Retain)
	for _, service := range []api.Service{first, second} {
		ensure(t, provider, service, false)
		ensure(t, provider, service, true)
		dsn := cluster.bindings[provider.SecretName(service)]
		conn := openDB(t, dsn)
		_, err = conn.ExecContext(t.Context(), "CREATE TABLE sample AS SELECT 42 AS value")
		if err != nil {
			t.Fatal(err)
		}
		closeDB(t, conn)
	}
	one := cluster.bindings[provider.SecretName(first)]
	two := cluster.bindings[provider.SecretName(second)]
	checkDenied(t, one, two)
	checkDenied(t, two, one)
	ensure(t, provider, first, true)
	checkRow(t, one)
	remove(t, provider, first, false)
	remove(t, provider, first, true)
	checkRow(t, two)
	remove(t, provider, second, true)
	checkDenied(t, two, two)
	if len(cluster.records) != 1 {
		t.Fatal("wrong database retention")
	}
}

func preview(uid, policy string) api.Service {
	var service api.Service
	service.Metadata.UID = uid
	service.Metadata.Name = "example"
	service.Spec.Postgres = "test"
	service.Spec.Retention = policy

	return service
}

func ensure(t *testing.T, provider *postgres.Provider, service api.Service, want bool) {
	t.Helper()
	ready, err := provider.Ensure(service)
	if err != nil || ready != want {
		t.Fatalf("expected ready=%t, got %t: %v", want, ready, err)
	}
}

func remove(t *testing.T, provider *postgres.Provider, service api.Service, want bool) {
	t.Helper()
	done, err := provider.Remove(service)
	if err != nil || done != want {
		t.Fatalf("expected done=%t, got %t: %v", want, done, err)
	}
}

func (cluster *fixture) Do(method, path, _ string, input, output any) error {
	switch method {
	case http.MethodGet:
		record, ok := cluster.records[path]
		if !ok {
			return &kube.Error{Code: http.StatusNotFound, Message: "missing"}
		}
		if json.Unmarshal(record, output) != nil {
			cluster.test.Fatal("decode database")
		}
	case http.MethodPost:
		cluster.create(path, input)
	case http.MethodDelete:
		name := "kosm_" + strings.TrimPrefix(filepath.Base(path), "kosm-")
		cluster.sql("DROP DATABASE " + pq.QuoteIdentifier(name))
		delete(cluster.records, path)
	default:
		cluster.test.Fatal("unexpected method")
	}

	return nil
}

func (cluster *fixture) create(path string, input any) {
	payload, err := json.Marshal(input)
	if err != nil {
		cluster.test.Fatal(err)
	}
	var record struct {
		Metadata map[string]string `json:"metadata"`
		Spec     struct {
			Name    string `json:"name"`
			Owner   string `json:"owner"`
			Cluster struct {
				Name string `json:"name"`
			} `json:"cluster"`
			Policy string `json:"databaseReclaimPolicy"`
			Ensure string `json:"ensure"`
		} `json:"spec"`
		Data map[string][]byte `json:"data"`
	}
	if strings.HasSuffix(path, "/secrets") {
		var secret struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Data map[string][]byte `json:"data"`
		}
		if json.Unmarshal(payload, &secret) != nil {
			cluster.test.Fatal("decode binding")
		}
		cluster.bindings[secret.Metadata.Name] = string(secret.Data[postgres.DSNKey])

		return
	}
	if json.Unmarshal(payload, &record) != nil || record.Spec.Cluster.Name != "test" ||
		record.Spec.Owner != record.Spec.Name {
		cluster.test.Fatal("invalid database request")
	}
	name := pq.QuoteIdentifier(record.Spec.Name)
	cluster.sql("CREATE DATABASE " + name + " OWNER " + name)
	record.Metadata["uid"] = "database-uid"
	stored, err := json.Marshal(
		map[string]any{
			"metadata": record.Metadata,
			"spec":     record.Spec,
			"status":   map[string]bool{"applied": true},
		},
	)
	if err != nil {
		cluster.test.Fatal(err)
	}
	cluster.records[path+"/"+record.Metadata["name"]] = stored
}

func (cluster *fixture) sql(statement string) {
	cmd := exec.CommandContext(cluster.test.Context(), "psql", "-Xq", "-v", "ON_ERROR_STOP=1")
	cmd.Stdin = strings.NewReader(statement)
	output, err := cmd.CombinedOutput()
	if err != nil {
		cluster.test.Fatalf("local SQL: %s", output)
	}
}

func parse(t *testing.T, dsn string) *url.URL {
	t.Helper()
	address, err := url.Parse(dsn)
	if err != nil || address.Query().Get("sslmode") != "verify-full" ||
		address.Query().Get("sslrootcert") != postgres.CAPath {
		t.Fatal("invalid TLS binding")
	}

	return address
}

func checkDenied(t *testing.T, own, other string) {
	t.Helper()
	wrong := parse(t, own)
	wrong.Path = parse(t, other).Path
	conn := openDB(t, wrong.String())
	defer closeDB(t, conn)
	err := conn.PingContext(t.Context())
	if err == nil {
		t.Fatal("unexpected cross-database access")
	}
}

func openDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	address := parse(t, dsn)
	params := address.Query()
	params.Set("sslrootcert", os.Getenv("KOSM_LOCAL_TEST_CA"))
	address.RawQuery = params.Encode()
	connector, err := pq.NewConnector(address.String())
	if err != nil {
		t.Fatal("invalid DSN")
	}

	return sql.OpenDB(connector)
}

func closeDB(t *testing.T, conn *sql.DB) {
	t.Helper()
	err := conn.Close()
	if err != nil {
		t.Fatal(err)
	}
}

func checkRow(t *testing.T, dsn string) {
	t.Helper()
	conn := openDB(t, dsn)
	defer closeDB(t, conn)
	var value int
	err := conn.QueryRowContext(t.Context(), "SELECT value FROM sample").Scan(&value)
	if err != nil || value != 42 {
		t.Fatal("lost sample row", err)
	}
}
