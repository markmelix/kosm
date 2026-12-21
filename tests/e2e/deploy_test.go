// Package e2e_test exercises the authenticated CLI deployment workflow.
package e2e_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"flag"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

var deployed = flag.Bool("deployed", false, "run against the disposable deployment fixture")

func TestDeploy(t *testing.T) {
	if !*deployed {
		t.Skip("use just test-e2e")
	}

	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	marker := rand.Text()
	write(t, "kosm.toml", `version = 1
[service]
name = "hello"
port = 8080
`)
	write(t, "Dockerfile", `FROM busybox:1.37.0
COPY --chown=65532:65532 index.html /www/index.html
USER 65532:65532
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
`)
	write(t, "index.html", marker)

	login(t)
	output := kosm(t, "deploy", "--timeout=2m")
	lines := strings.Split(output, "\n")
	address := lines[len(lines)-1]
	if address != "http://hello.apps.kosm.test" {
		t.Fatalf("unexpected deployment URL: %q", address)
	}

	checkResponse(t, address, marker)
	if status := kosm(
		t,
		"status",
	); !strings.Contains(status, "hello: Ready") ||
		!strings.Contains(status, address) {
		t.Fatalf("unexpected status: %s", status)
	}

	kosm(t, "destroy")
	waitForRemoval(t, address)
}

func write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func login(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/tmp/kosm", "login")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	scanner := bufio.NewScanner(stdout)

	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "https://keycloak:8443/") {
			authorize(t, scanner.Text())
		}
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("login: %v", err)
	}

	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

func authorize(t *testing.T, address string) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}

	client := http.Client{Jar: jar, Timeout: 15 * time.Second}
	page, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}

	defer page.Body.Close()
	action := loginAction(t, page)
	credentials := url.Values{"username": {"developer"}, "password": {os.Getenv("TEST_PASSWORD")}}
	response, err := client.PostForm(action, credentials)
	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()
	callback := response.Request.URL
	if callback.Host != "127.0.0.1:43873" || callback.Path != "/callback" ||
		response.StatusCode != http.StatusOK {
		t.Fatalf("login stopped at %s: %s", callback.Path, response.Status)
	}
}

func loginAction(t *testing.T, page *http.Response) string {
	t.Helper()
	parser := html.NewTokenizer(page.Body)

	for {
		switch parser.Next() {
		case html.ErrorToken:
			t.Fatalf("no login form: %s", page.Status)
		case html.StartTagToken:
			token := parser.Token()
			if token.Data != "form" {
				continue
			}

			for _, attr := range token.Attr {
				if attr.Key == "action" && strings.HasPrefix(attr.Val, "https://keycloak:8443/") {
					return attr.Val
				}
			}
		}
	}
}

func kosm(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/tmp/kosm", args...)
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("kosm %v: %v: %s", args, err, data)
	}

	t.Logf("kosm %v: %s", args, data)

	return strings.TrimSpace(string(data))
}

func checkResponse(t *testing.T, address, marker string) {
	t.Helper()
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(data) != marker {
		t.Fatalf("unexpected application response: %s %q (%v)", response.Status, data, err)
	}
}

func waitForRemoval(t *testing.T, address string) {
	t.Helper()
	client := http.Client{Timeout: 3 * time.Second}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	for {
		response, err := client.Get(address)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusNotFound {
				return
			}
		}

		select {
		case <-ctx.Done():
			t.Fatal("route did not return 404 after destroy")
		case <-ticker.C:
		}
	}
}
