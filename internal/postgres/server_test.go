package postgres_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

func startPostgres(t *testing.T) string {
	t.Helper()

	for _, key := range []string{"PGHOSTADDR", "PGSERVICE", "PGSERVICEFILE", "PGOPTIONS"} {
		t.Setenv(key, "")
		err := os.Unsetenv(key)
		if err != nil {
			t.Fatal(err)
		}
	}

	dir := t.TempDir()
	t.Chdir(dir)
	data := filepath.Join(dir, "db")
	port := localPort(t)
	t.Setenv("PGDATA", data)
	t.Setenv("PGHOST", "127.0.0.1")
	t.Setenv("PGPORT", strconv.Itoa(port))

	t.Setenv("PGDATABASE", "postgres")
	t.Setenv("PGSSLMODE", "verify-full")
	t.Setenv("PGSSLROOTCERT", filepath.Join(data, "server.crt"))
	password := rand.Text()
	t.Setenv("PGPASSWORD", password)
	err := os.WriteFile("admin", []byte(password+"\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	initServer(t)
	runTool(
		t,
		exec.CommandContext(
			t.Context(),
			"pg_ctl",
			"-l",
			"log",
			"-o",
			"-k . -h 127.0.0.1 -c ssl=on",
			"start",
		),
	)
	t.Cleanup(func() {
		const timeout = 15 * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		runTool(t, exec.CommandContext(ctx, "pg_ctl", "-m", "fast", "stop"))
	})

	return testConfig(t, dir, filepath.Join(data, "server.crt"), port)
}

func initServer(t *testing.T) {
	t.Helper()
	initArgs := []string{
		"-U",
		"testadmin",
		"--pwfile=admin",
		"--auth-local=reject",
		"--auth-host=reject",
		"--no-locale",
		"-E",
		"UTF8",
	}
	runTool(t, exec.CommandContext(t.Context(), "initdb", initArgs...))
	certArgs := []string{
		"req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
		"-keyout", "db/server.key", "-out", "db/server.crt",
		"-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1",
	}
	runTool(t, exec.CommandContext(t.Context(), "openssl", certArgs...))
	rules := strings.Join([]string{
		"hostssl postgres testadmin 127.0.0.1/32 scram-sha-256",
		"hostssl postgres kosm_provisioner 127.0.0.1/32 scram-sha-256",
		"hostssl sameuser /^kosm_[0-9a-f]{32}$ 127.0.0.1/32 scram-sha-256",
		"host all /^kosm_[0-9a-f]{32}$ all reject",
	}, "\n")
	err := os.WriteFile("db/pg_hba.conf", []byte(rules), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func localPort(t *testing.T) int {
	t.Helper()
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr, ok := listener.Addr().(*net.TCPAddr)
	err = listener.Close()
	if err != nil || !ok {
		t.Fatal("cannot reserve a local port")
	}

	return addr.Port
}

func runTool(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", cmd.Args[0], err, output)
	}
}

func testConfig(t *testing.T, dir, cert string, port int) string {
	t.Helper()
	password := rand.Text()
	localSQL(
		t,
		"CREATE ROLE kosm_provisioner LOGIN CREATEROLE PASSWORD '"+password+"'; "+
			"GRANT EXECUTE ON FUNCTION pg_control_system() TO kosm_provisioner;",
	)
	target := map[string]any{
		"systemId":                  systemIdentifier(t),
		"sameUserIsolationVerified": true,
		"namespace":                 "postgres",
		"host":                      "127.0.0.1",
		"port":                      port,
		"user":                      "kosm_provisioner",
		"password":                  password,
		"key":                       rand.Text() + rand.Text(),
		"caFile":                    cert,
	}
	data, err := json.Marshal(map[string]any{"test": target})
	path := filepath.Join(dir, "config.json")
	if err != nil || os.WriteFile(path, data, 0o600) != nil {
		t.Fatal("cannot write test config")
	}

	return path
}

func localSQL(t *testing.T, statement string) {
	t.Helper()

	conn := openAdmin(t)
	defer closeDB(t, conn)

	_, err := conn.ExecContext(t.Context(), statement)
	if err != nil {
		t.Fatalf("local SQL failed: %v", err)
	}
}

func systemIdentifier(t *testing.T) string {
	t.Helper()

	conn := openAdmin(t)
	defer closeDB(t, conn)

	var systemID string
	err := conn.QueryRowContext(t.Context(), "SELECT system_identifier::text FROM pg_control_system()").
		Scan(&systemID)
	if err != nil {
		t.Fatalf("read system identifier: %v", err)
	}

	return systemID
}

func openAdmin(t *testing.T) *sql.DB {
	t.Helper()

	connector, err := pq.NewConnector("")
	if err != nil {
		t.Fatal("invalid local SQL configuration")
	}

	return sql.OpenDB(connector)
}
