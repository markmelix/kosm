// Package postgres_test exercises provisioning and cleanup with a disposable PostgreSQL server.
package postgres_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
	"github.com/markmelix/kosm/internal/postgres"
)

type fixture struct {
	miss                 string
	failNextSecretCreate bool
	test                 *testing.T
	records              map[string][]byte
	bindings             map[string]string
}

func TestPreviewRoles(t *testing.T) {
	if os.Getenv("KOSM_TEST_POSTGRES") != "1" {
		t.Skip("set KOSM_TEST_POSTGRES=1 to run disposable PostgreSQL")
	}

	t.Setenv("PGUSER", "testadmin")
	file := startPostgres(t)
	cluster := &fixture{
		miss:                 "",
		failNextSecretCreate: false,
		test:                 t,
		records:              map[string][]byte{},
		bindings:             map[string]string{},
	}
	provider, err := postgres.Load(file, "preview", cluster)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(provider.Close)
	first := preview("one", "delete")
	second := preview("two", api.Retain)
	first.Status.PostgresTarget, err = provider.Target(first)
	if err != nil {
		t.Fatal(err)
	}

	second.Status.PostgresTarget = first.Status.PostgresTarget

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
	checkSecretPublishRetry(t, provider, cluster, first, one)
	checkDrift(t, provider, cluster, first, one)
	checkMissingRetained(t, provider, cluster, second, two)
	checkRow(t, one)
	checkRotation(t, file, cluster, first, one)
	remove(t, provider, first, false)
	remove(t, provider, first, true)
	checkRow(t, two)
	checkDraining(t, provider, second, two)
	if len(cluster.records) != 4 {
		t.Fatal("wrong database retention")
	}
}

func checkSecretPublishRetry(
	t *testing.T,
	provider *postgres.Provider,
	cluster *fixture,
	service api.Service,
	dsn string,
) {
	t.Helper()

	secret := "/api/v1/namespaces/preview/secrets/" + provider.SecretName(service)
	delete(cluster.records, secret)
	cluster.failNextSecretCreate = true

	ready, err := provider.Ensure(service)
	if ready || err == nil || postgres.Terminal(err) {
		t.Fatalf("expected a retryable publish error, got ready=%t, err=%v", ready, err)
	}

	ensure(t, provider, service, true)
	checkRow(t, dsn)
}

func checkMissingRetained(
	t *testing.T,
	provider *postgres.Provider,
	cluster *fixture,
	service api.Service,
	dsn string,
) {
	t.Helper()
	service.Status.PostgresBound = true
	role := strings.TrimPrefix(parse(t, dsn).Path, "/")
	path := "/apis/postgresql.cnpg.io/v1/namespaces/postgres/databases/" + strings.Replace(
		role,
		"_",
		"-",
		1,
	)
	record := cluster.records[path]
	delete(cluster.records, path)
	ready, err := provider.Ensure(service)
	if ready || !postgres.Terminal(err) || cluster.records[path] != nil {
		t.Fatal("silently recreated a retained database")
	}

	cluster.records[path] = record
	ensure(t, provider, service, true)
}

func checkDrift(
	t *testing.T,
	provider *postgres.Provider,
	cluster *fixture,
	service api.Service,
	dsn string,
) {
	t.Helper()
	service.Status.PostgresReady = true
	secret := "/api/v1/namespaces/preview/secrets/" + provider.SecretName(service)
	delete(cluster.records, secret)
	ensure(t, provider, service, true)
	original := cluster.records[secret]
	cluster.records[secret] = []byte(`{"immutable":true}`)
	cluster.miss = secret
	ready, err := provider.Ensure(service)
	if ready || !postgres.Terminal(err) {
		t.Fatal("accepted foreign immutable Secret on conflict")
	}

	cluster.records[secret] = original
	role := strings.TrimPrefix(parse(t, dsn).Path, "/")
	ensure(t, provider, service, true)
	cluster.sql("ALTER ROLE " + pq.QuoteIdentifier(role) + " NOLOGIN")
	ensure(t, provider, service, true)
	checkDenied(t, dsn, dsn)
	service.Metadata.ResourceVersion = "changed"
	ensure(t, provider, service, true)
	path := "/apis/postgresql.cnpg.io/v1/namespaces/postgres/databases/" + strings.Replace(
		role,
		"_",
		"-",
		1,
	)
	record := cluster.records[path]

	for _, change := range [][2]string{
		{`"observedGeneration":2`, `"observedGeneration":1`},
		{`"applied":true`, `"applied":false`},
		{`"generation":2`, `"generation":2,"deletionTimestamp":"now"`},
	} {
		cluster.records[path] = []byte(strings.Replace(string(record), change[0], change[1], 1))
		ensure(t, provider, service, false)
	}

	delete(cluster.records, path)
	_, err = provider.Remove(service)
	if err == nil {
		t.Fatal("orphaned database ignored")
	}

	cluster.records[path] = record
	ensure(t, provider, service, true)
	service.Status.PostgresTarget = "replacement"
	_, err = provider.Remove(service)
	if !postgres.Terminal(err) {
		t.Fatal("accepted another target")
	}
}

func checkRotation(
	t *testing.T,
	file string,
	cluster *fixture,
	service api.Service,
	original string,
) {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		t.Fatal(err)
	}

	var config map[string]map[string]any
	if json.Unmarshal(data, &config) != nil {
		t.Fatal("invalid fixture config")
	}

	target := config[service.Spec.Postgres]
	target["key"] = strings.Repeat("x", 64)
	path := filepath.Join(t.TempDir(), "config.json")
	encoded, err := json.Marshal(config)
	if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
		t.Fatal("write fixture config")
	}

	rotated, err := postgres.Load(path, "preview", cluster)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(rotated.Close)
	target["systemId"] = "0"
	encoded, err = json.Marshal(config)
	if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
		t.Fatal("write fixture config")
	}

	invalid, err := postgres.Load(path, "preview", cluster)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(invalid.Close)
	fingerprint, err := invalid.Target(service)
	if fingerprint != "" || !postgres.Terminal(err) {
		t.Fatal("pinned an unverified system identifier")
	}

	ensure(t, rotated, service, true)
	checkDenied(t, original, original)
	checkRow(t, cluster.bindings[rotated.SecretName(service)])
}

func checkDraining(t *testing.T, provider *postgres.Provider, second api.Service, two string) {
	t.Helper()
	pool := openDB(t, two)
	err := pool.PingContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	remove(t, provider, second, false)
	closeDB(t, pool)
	remove(t, provider, second, true)
	checkDenied(t, two, two)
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
		if strings.Contains(path, "/clusters/") {
			err := json.Unmarshal([]byte(`{"metadata":{"uid":"target"}}`), output)
			if err != nil {
				cluster.test.Fatal(err)
			}

			return nil
		}

		record, exists := cluster.records[path]
		if path == cluster.miss {
			cluster.miss = ""
			exists = false
		}

		if !exists {
			return &kube.Error{Code: http.StatusNotFound, Message: "missing"}
		}

		if json.Unmarshal(record, output) != nil {
			cluster.test.Fatal("decode database")
		}
	case http.MethodPost:
		if strings.HasSuffix(path, "/secrets") && cluster.failNextSecretCreate {
			cluster.failNextSecretCreate = false

			return &kube.Error{
				Code:    http.StatusServiceUnavailable,
				Message: "temporary Secret write failure",
			}
		}

		payload, err := json.Marshal(input)
		var object struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		if err != nil || json.Unmarshal(payload, &object) != nil {
			cluster.test.Fatal("invalid resource")
		}

		if _, exists := cluster.records[path+"/"+object.Metadata.Name]; exists {
			return &kube.Error{Code: http.StatusConflict, Message: "already exists"}
		}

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

		cluster.records[path+"/"+secret.Metadata.Name] = payload
		cluster.bindings[secret.Metadata.Name] = string(secret.Data[postgres.DSNKey])

		return
	}

	if json.Unmarshal(payload, &record) != nil || record.Spec.Cluster.Name != "test" ||
		record.Spec.Owner != record.Spec.Name {
		cluster.test.Fatal("invalid database request")
	}

	name := pq.QuoteIdentifier(record.Spec.Name)
	cluster.sql("CREATE DATABASE " + name + " OWNER " + name)
	meta := map[string]any{"uid": "database-uid", "generation": 2, "resourceVersion": "23"}
	stored, err := json.Marshal(
		map[string]any{
			"metadata": meta,
			"spec":     record.Spec,
			"status":   map[string]any{"applied": true, "observedGeneration": 2},
		},
	)
	if err != nil {
		cluster.test.Fatal(err)
	}

	cluster.records[path+"/"+record.Metadata["name"]] = stored
}

func (cluster *fixture) sql(statement string) {
	localSQL(cluster.test, statement)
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
	params.Set("sslrootcert", filepath.Join(os.Getenv("PGDATA"), "server.crt"))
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
