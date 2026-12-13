package integration_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func testAPI(t *testing.T) {
	endpoint := ingress(t)
	body := request(t, endpoint, "api.kosm.test", "/v1/login", http.StatusOK)
	var login struct{ Issuer, ClientID string }
	if err := json.Unmarshal(
		[]byte(body),
		&login,
	); err != nil || login.Issuer != "https://dex:5556" ||
		login.ClientID != "kosm-cli" {
		t.Fatalf("unexpected login configuration: %s", body)
	}
	request(t, endpoint, "api.kosm.test", "/v1/session", http.StatusUnauthorized)
}

func testWrongRepository(t *testing.T) {
	name := serviceName()
	create(t, name, "localhost:5000/kosm/other@sha256:"+strings.Repeat("a", 64))
	waitPhase(t, name, "Failed")
	message := kube(t, "get", "kosmservice", name, "-o", "jsonpath={.status.message}")
	if !strings.Contains(message, "platform policy") {
		t.Fatal(message)
	}
}

func testServiceLifecycle(t *testing.T) {
	name := serviceName()
	image := build(t, name)
	create(t, name, image)
	waitPhase(t, name, "Ready")
	t.Chdir(t.TempDir())
	manifest := fmt.Sprintf("version = 1\n[service]\nname = %q\nport = 8080\n", name)
	if err := os.WriteFile("kosm.toml", []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	host := name + ".apps.kosm.test"
	status := run(t, "kosm", "status")
	for _, want := range []string{name + ": Ready", image, "http://" + host} {
		if !strings.Contains(status, want) {
			t.Fatalf("expected %q in %s", want, status)
		}
	}
	endpoint := ingress(t)
	checkApp(t, endpoint, host)
	uid := kube(t, "get", "kosmservice", name, "-o", "jsonpath={.metadata.uid}")
	resource := name + "-" + uid[:8]
	kube(t, "delete", "service", resource)
	kube(t, "wait", "--for=create", "service/"+resource, "--timeout=45s")
	checkApp(t, endpoint, host)
	run(t, "kosm", "destroy")
	for _, kind := range []string{"deployment", "ingress", "service"} {
		kube(t, "wait", "--for=delete", kind+"/"+resource, "--timeout=60s")
	}
}

func serviceName() string {
	return "app-" + strings.ToLower(rand.Text()[:10])
}

func create(t *testing.T, name, image string) {
	t.Helper()
	manifest := fmt.Sprintf(
		`{"apiVersion":"platform.kosm.io/v1alpha1","kind":"KosmService","metadata":{"name":%q},"spec":{"image":%q,"port":8080}}`,
		name,
		image,
	)
	input(t, manifest, "kubectl", "-n", "kosm-test", "create", "-f", "-")
	t.Cleanup(func() {
		cmd := exec.Command(
			"kubectl",
			"-n",
			"kosm-test",
			"delete",
			"kosmservice",
			name,
			"--ignore-not-found",
			"--timeout=30s",
		)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("cleanup: %v: %s", err, data)
		}
	})
}

func waitPhase(t *testing.T, name, phase string) {
	t.Helper()
	kube(t, "wait", "--for=jsonpath={.status.phase}="+phase, "kosmservice/"+name, "--timeout=120s")
}

func build(t *testing.T, name string) string {
	t.Helper()
	repository := "localhost:5000/kosm/" + name
	script := `set -eu
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
echo kosm-ready > index.html
cat > Dockerfile <<'EOF'
FROM busybox:1.37.0
COPY index.html /www/index.html
USER 65532:65532
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
EOF
buildctl build --frontend dockerfile.v0 --local context=. --local dockerfile=. --output "type=image,name=$1:test,push=true,registry.insecure=true" --metadata-file metadata.json
cat metadata.json`
	data := kube(t, "exec", "buildkit", "--", "sh", "-c", script, "build", repository)
	var metadata map[string]any
	if err := json.Unmarshal([]byte(data), &metadata); err != nil {
		t.Fatal(err)
	}
	digest, ok := metadata["containerimage.digest"].(string)
	if !ok {
		t.Fatalf("missing digest: %s", data)
	}
	return repository + "@" + digest
}

func ingress(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	cmd := exec.CommandContext(
		ctx,
		"kubectl",
		"-n",
		"default",
		"port-forward",
		"--address=127.0.0.1",
		"service/traefik",
		":80",
	)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	var port int
	if _, err := fmt.Fscanf(
		bufio.NewReader(stdout),
		"Forwarding from 127.0.0.1:%d",
		&port,
	); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func checkApp(t *testing.T, endpoint, host string) {
	t.Helper()
	if body := request(t, endpoint, host, "/", 200); strings.TrimSpace(body) != "kosm-ready" {
		t.Fatalf("unexpected application response: %q", body)
	}
}

func request(t *testing.T, endpoint, host, path string, status int) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	client := http.Client{Timeout: 3 * time.Second}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		resp, err := client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == status && readErr == nil {
				return string(body)
			}
			err = fmt.Errorf("%s: %s (%v)", resp.Status, body, readErr)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s%s: expected %d: %v", host, path, status, err)
		case <-ticker.C:
		}
	}
}
