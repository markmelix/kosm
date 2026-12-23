// Package e2e_test exercises the authenticated CLI deployment workflow.
package e2e_test

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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

	first, second := openFixture(t)
	browserURL := recordBrowserLaunch(t)
	login(t, browserURL)
	checkSessionRefresh(t)
	const address = "http://hello.apps.kosm.test"

	image := buildOnly(t, first)
	checkServiceMissing(t)
	checkDirtyCheckout(t, second)
	checkUnpushedCommit(t, second)
	checkDeployOutput(t, address, "deploy", "--commit", first, "--timeout=2m")
	checkResponse(t, address, "First release")
	checkDeployStatus(t, address, image, first)
	checkServiceList(t, address)

	checkDeployOutput(t, address, "deploy", "--timeout=2m")
	checkResponse(t, address, "Second release")

	checkDeployOutput(t, address, "rollback", "--commit", first, "--timeout=2m")
	checkResponse(t, address, "First release")
	checkDeployStatus(t, address, image, first)

	kosm(t, "destroy")
	waitForRemoval(t, address)
}

func checkServiceList(t *testing.T, address string) {
	t.Helper()

	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "kosm", "session.json")
	var token string
	err := json.Unmarshal(readSessionFile(t, path)["accessToken"], &token)
	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(
		t.Context(), http.MethodGet, os.Getenv("KOSM_API_URL")+"/v1/services", nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	request.Header.Set("Authorization", "Bearer "+token)
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list services: %s", response.Status)
	}

	var services []struct {
		Name  string `json:"name"`
		Phase string `json:"phase"`
		URL   string `json:"url"`
	}

	err = json.NewDecoder(response.Body).Decode(&services)
	if err != nil {
		t.Fatal(err)
	}

	if len(services) != 1 || services[0].Name != "hello" ||
		services[0].Phase != "Ready" || services[0].URL != address {
		t.Fatalf("unexpected services: %+v", services)
	}
}

func checkSessionRefresh(t *testing.T) {
	t.Helper()

	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "kosm", "session.json")
	before := readSessionFile(t, path)
	if len(before["refreshToken"]) == 0 || string(before["refreshToken"]) == `""` {
		t.Fatal("login did not obtain a refresh token")
	}

	expired, err := json.Marshal(time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	access := string(before["accessToken"])
	before["expiry"] = expired

	body, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}

	write(t, path, string(body))
	checkServiceMissing(t)

	after := readSessionFile(t, path)
	if string(after["accessToken"]) == access ||
		string(after["refreshToken"]) == string(before["refreshToken"]) {
		t.Fatal("CLI did not save rotated credentials")
	}
}

func readSessionFile(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var current map[string]json.RawMessage
	err = json.Unmarshal(body, &current)
	if err != nil {
		t.Fatal(err)
	}

	return current
}

func checkDirtyCheckout(t *testing.T, commit string) {
	t.Helper()

	write(t, "index.html", "uncommitted")
	rejectDeploy(t, "commit or remove local changes")
	git(t, "reset", "--hard", commit)
}

func checkUnpushedCommit(t *testing.T, commit string) {
	t.Helper()

	git(t, "-c", "user.name=Kosm Test", "-c", "user.email=kosm@example.test",
		"commit", "--allow-empty", "-m", "Unpushed fixture")
	rejectDeploy(t, "commit is not reachable")
	git(t, "reset", "--hard", commit)
}

func rejectDeploy(t *testing.T, message string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "/tmp/kosm", "deploy", "--timeout=2m")
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), message) {
		t.Fatalf("expected deploy rejection containing %q: %v: %s", message, err, output)
	}
}

func git(t *testing.T, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git")
	cmd.Args = append(cmd.Args, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}

	return strings.TrimSpace(string(output))
}

func buildOnly(t *testing.T, commit string) string {
	t.Helper()
	head := git(t, "rev-parse", "HEAD")
	git(t, "reset", "--hard", commit)
	defer git(t, "reset", "--hard", head)

	cmd := exec.CommandContext(t.Context(), "/tmp/kosm", "build")
	var progress strings.Builder
	cmd.Stderr = &progress

	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("kosm build: %v: %s", err, progress.String())
	}

	image := strings.TrimSpace(string(output))
	if !strings.HasPrefix(image, "localhost:5000/kosm/hello@sha256:") ||
		string(output) != image+"\n" ||
		strings.ContainsAny(image, " \r\n\t") {
		t.Fatalf("unexpected build stdout: %q", output)
	}

	if !strings.Contains(progress.String(), "load build definition") {
		t.Fatalf("missing BuildKit progress in stderr: %s", progress.String())
	}

	return image
}

func checkServiceMissing(t *testing.T) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/tmp/kosm", "status")
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "Kosm API (404)") {
		t.Fatalf("build should leave service absent: %v: %s", err, output)
	}
}

func checkDeployOutput(t *testing.T, address string, args ...string) string {
	t.Helper()
	output := kosm(t, args...)
	lines := strings.Split(output, "\n")
	if lines[len(lines)-1] != address {
		t.Fatalf("unexpected deployment output: %q", output)
	}

	return output
}

func checkDeployStatus(t *testing.T, address, image, commit string) {
	t.Helper()
	status := kosm(t, "status")
	if !strings.Contains(status, "hello: Ready") || !strings.Contains(status, "Image: "+image) ||
		!strings.Contains(status, address) || !strings.Contains(status, "@"+commit) {
		t.Fatalf("unexpected status: %s", status)
	}
}

func write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func recordBrowserLaunch(t *testing.T) string {
	t.Helper()

	bin := t.TempDir()
	urlFile := filepath.Join(bin, "sign-in-url")
	t.Setenv("KOSM_TEST_BROWSER_URL", urlFile)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	opener := filepath.Join(bin, "xdg-open")
	write(t, opener, "#!/bin/sh\nprintf '%s\\n' \"$1\" > \"$KOSM_TEST_BROWSER_URL\"\n")
	err := os.Chmod(opener, 0o700)
	if err != nil {
		t.Fatal(err)
	}

	return urlFile
}

func login(t *testing.T, browserURL string) {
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
	var address string

	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "https://keycloak:8443/") {
			address = scanner.Text()
			authorize(t, address)
		}
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("login: %v", err)
	}

	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}

	opened, err := os.ReadFile(browserURL)
	if err != nil || address == "" || strings.TrimSpace(string(opened)) != address {
		t.Fatal("login did not open the printed sign-in URL")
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
