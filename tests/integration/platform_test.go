package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPlatform(t *testing.T) {
	t.Helper()

	repo := t.TempDir()
	binary := filepath.Join(t.TempDir(), "kosm-platform")
	name := serviceName()
	image := build(t, name)
	run(t, "go", "-C", "../..", "build", "-o", binary, "./cmd/kosm-platform")
	if err := os.CopyFS(repo, os.DirFS("../../examples/platform")); err != nil {
		t.Fatal(err)
	}

	stack := fmt.Sprintf(`version = 2
[[modules]]
name = "argo-cd"
path = "argocd"
[services.%s]
image = %q
port = 8080
`, name, image)
	file := filepath.Join(repo, "kosm.toml")
	if err := os.WriteFile(file, []byte(stack), 0o600); err != nil {
		t.Fatal(err)
	}

	run(t, "git", "-C", repo, "init", "--initial-branch=main")
	run(t, "git", "-C", repo, "add", ".")
	run(t, "git", "-C", repo, "-c", "user.name=Kosm",
		"-c", "user.email=kosm@example.test", "commit", "-m", "declare the platform")

	const remote = "https://git.example.test/platform.git"
	t.Setenv("KOSM_STACK_REPOSITORY", remote)
	t.Setenv("KOSM_STACK_BRANCH", "main")
	t.Setenv("KOSM_STACK_NAMESPACE", "kosm-test")
	t.Setenv("KOSM_STACK_IMAGE_PREFIX", "localhost:5000/kosm")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", remote)

	revision := run(t, "git", "-C", repo, "rev-parse", "HEAD")
	if output := run(t, binary, "sync"); output != "" {
		t.Log(output)
	}

	run(
		t,
		"kubectl",
		"-n",
		"argocd",
		"rollout",
		"status",
		"deployment/argocd-server",
		"--timeout=150s",
	)
	waitPhase(t, name, "Ready")
	checkApp(t, ingress(t), name+".apps.kosm.test")

	initial := kube(t, "get", "kosmservice", name, "-o", "jsonpath={.metadata.generation}")
	run(t, binary, "sync")
	if got := kube(
		t,
		"get",
		"kosmservice",
		name,
		"-o",
		"jsonpath={.metadata.generation}",
	); got != initial {
		t.Fatalf("reconciling %s again changed generation from %s to %s", revision, initial, got)
	}

	patched := strings.Replace(stack, "port = 8080", "port = 8081", 1)
	if err := os.WriteFile(file, []byte(patched), 0o600); err != nil {
		t.Fatal(err)
	}

	run(t, "git", "-C", repo, "-c", "user.name=Kosm",
		"-c", "user.email=kosm@example.test", "commit", "-am", "change the service port")
	run(t, binary, "sync")
	if got := kube(t, "get", "kosmservice", name, "-o", "jsonpath={.spec.port}"); got != "8081" {
		t.Fatalf("expected port 8081 after the Git update, got %s", got)
	}
}
