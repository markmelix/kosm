package e2e_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"testing"
	"time"
)

func openFixture(t *testing.T) (string, string) {
	t.Helper()

	git(t, "init", "-b", "main")
	git(t, "config", "user.name", "Kosm Test")
	git(t, "config", "user.email", "kosm@example.test")
	var remote url.URL
	remote.Scheme, remote.Host, remote.Path = "https", "github.com", "/kosm-fixture/demo"
	git(t, "remote", "add", "origin", remote.String())
	write(t, "kosm.toml", "version = 1\n[service]\nname = \"hello\"\nport = 8080\n")
	write(t, "Dockerfile", `FROM busybox:1.37.0
COPY --chown=65532:65532 index.html /www/index.html
USER 65532:65532
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
`)
	first := commitFixture(t, "First release")
	second := commitFixture(t, "Second release")
	git(t, "update-ref", "refs/remotes/origin/main", second)
	git(t, "branch", "--set-upstream-to", "origin/main")
	startGitHubFixture(t, first, second)

	return first, second
}

func commitFixture(t *testing.T, content string) string {
	t.Helper()

	write(t, "index.html", content)
	git(t, "add", ".")
	git(t, "commit", "-m", content)

	return git(t, "rev-parse", "HEAD")
}

func startGitHubFixture(t *testing.T, first, second string) {
	t.Helper()

	prefix := "/repos/kosm-fixture/demo"
	routes := http.NewServeMux()
	routes.HandleFunc(
		"GET "+prefix+"/git/ref/heads/main",
		func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"object":{"sha":%q}}`, second)
		},
	)
	routes.HandleFunc(
		"GET "+prefix+"/compare/"+first+"..."+second,
		func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `{"status":"ahead"}`)
		},
	)
	routes.HandleFunc(
		"GET "+prefix+"/tarball/{commit}",
		func(w http.ResponseWriter, r *http.Request) {
			commit := r.PathValue("commit")
			if commit != first && commit != second {
				http.NotFound(w, r)

				return
			}

			serveFixtureArchive(w, r, commit)
		},
	)

	const fixtureTimeout = 10 * time.Second
	server := http.Server{Handler: routes, ReadHeaderTimeout: fixtureTimeout}
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), "tcp", ":8444")
	if err != nil {
		t.Fatal(err)
	}

	go func() { _ = server.ServeTLS(listener, "/github-tls/tls.crt", "/github-tls/tls.key") }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixtureTimeout)
		defer cancel()

		_ = server.Shutdown(ctx)
	})
}

func serveFixtureArchive(w http.ResponseWriter, r *http.Request, commit string) {
	command := exec.CommandContext(r.Context(), "git")
	command.Args = append(command.Args, "archive", "--format=tar.gz", "--prefix=demo/", commit)
	body, err := command.Output()
	if err != nil {
		http.Error(w, "could not archive fixture", http.StatusInternalServerError)

		return
	}

	_, _ = w.Write(body)
}
