package platform_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmelix/kosm/internal/platform"
)

func TestLockIsRepeatableAndKeepsCredentialsOut(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	root := t.TempDir()
	writeFixture(t, root, "kosm.toml", "[site]\nmanifest = \"objects.yaml\"\n")
	writeFixture(t, root, "objects.yaml", `apiVersion: v1
kind: Secret
metadata:
  name: private
  namespace: demo
stringData:
  password: fake-test-value-only
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: site
  namespace: demo
spec:
  template:
    spec:
      containers:
        - name: site
          image: registry.example/site:1@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
`)
	git := exec.CommandContext(ctx, "git", "init", "--quiet")
	git.Dir = root

	output, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("initialize fixture: %v: %s", err, output)
	}

	filename := filepath.Join(root, platform.LockName)
	options := platform.CompileOptions{}
	err = platform.Compile(ctx, root, filename, options)
	if err != nil {
		t.Fatal(err)
	}

	first := []byte(fixtureContent(t, root, platform.LockName))

	if bytes.Contains(first, []byte("fake-test-value-only")) ||
		!bytes.Contains(first, []byte("secretReferences")) {
		t.Fatal("expected a Secret reference without credential material")
	}

	options.Check = true
	err = platform.Compile(ctx, root, filename, options)
	if err != nil {
		t.Fatal(err)
	}

	writeFixture(t, root, "objects.yaml", strings.ReplaceAll(
		fixtureContent(t, root, "objects.yaml"), "name: site", "name: different",
	))
	err = platform.Compile(ctx, root, filename, options)
	if err == nil {
		t.Fatal("expected CI check to reject changed input")
	}
}

func TestLockedDeploymentRejectsForeignNamespaceBeforeKubectl(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFixture(t, root, platform.LockName, `{
        "schemaVersion": 1,
        "objects": [{
            "identity": "core/Service/foreign/site",
            "namespace": "foreign",
            "object": {"apiVersion": "v1", "kind": "Service", "metadata": {"name": "site", "namespace": "foreign"}}
        }]
    }`)
	err := platform.DeployLock(
		t.Context(), filepath.Join(root, platform.LockName),
		platform.LockScope{Namespace: "demo", Platform: false},
	)
	if err == nil || !strings.Contains(err.Error(), "unauthorized resource") {
		t.Fatalf("expected a scope rejection, got %v", err)
	}
}

func TestPinnedChartIgnoresNewerReleaseFromRepository(t *testing.T) {
	root := t.TempDir()
	output := t.TempDir()
	path := os.Getenv("PATH")
	t.Setenv("PATH", output+string(os.PathListSeparator)+path)
	t.Setenv("HELM_FIXTURE", root)
	writeFixture(t, root, "index", "10.20.14")
	writeFixture(t, output, "helm", `#!/bin/sh
set -eu
case "$1" in
pull)
  version=$(cat "$HELM_FIXTURE/index")
  for arg in "$@"; do
    case "$arg" in
    --version=*) version=${arg#--version=} ;;
    --destination=*) destination=${arg#--destination=} ;;
    esac
  done
  if test -f "$HELM_FIXTURE/$2-$version.tgz"; then
    cp "$HELM_FIXTURE/$2-$version.tgz" "$destination/$2-$version.tgz"
  else
    printf '%s' "$version" >"$destination/$2-$version.tgz"
  fi
  ;;
template)
  test "$(cat "$3")" = 10.20.14
  printf 'apiVersion: v1\nkind: ConfigMap\nmetadata: {name: pinned, namespace: argocd}\n'
  ;;
esac
`)
	platform.MakeExecutableForTest(t, output, "helm")

	platform.VerifyPinnedChartForTest(t.Context(), t, root)
	platform.VerifyLockedChartsForTest(t, root)
}

func writeFixture(t *testing.T, root, file, data string) {
	t.Helper()

	err := os.WriteFile(filepath.Join(root, file), []byte(data), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func fixtureContent(t *testing.T, root, file string) string {
	t.Helper()

	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()

	data, err := dir.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestExternalChartKeepsValuesWithinParentNamespace(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFixture(t, root, "kosm.toml", `[site]
chart = "chart"
namespace = "product"
settings.replicas = 2
`)
	name, replicas, err := platform.ExternalChartValuesForTest(root, "product")
	if err != nil || name != "attached" || replicas != int64(2) {
		t.Fatalf("expected the attached chart's inline settings, got %s %v %v", name, replicas, err)
	}

	_, _, err = platform.ExternalChartValuesForTest(root, "another")
	if err == nil {
		t.Fatal("expected an external chart in a foreign namespace to be rejected")
	}
}

func TestLockedRedisBootstrapNeverReplacesLiveCredentials(t *testing.T) {
	fixture := t.TempDir()
	t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REDIS_FIXTURE", fixture)
	writeFixture(t, fixture, "kubectl", `#!/bin/sh
set -eu
case "$1" in
get)
  if test "$2" = secret && test -f "$REDIS_FIXTURE/created"; then
    printf 'secret/argocd-redis\n'
  fi
  if test "$2" = deployment && test -f "$REDIS_FIXTURE/active"; then
    printf 'deployment/argo-cd-argocd-redis\n'
  fi
  ;;
apply)
  cat >/dev/null
  ;;
create)
  test ! -f "$REDIS_FIXTURE/created"
  grep -q '"auth":'
  touch "$REDIS_FIXTURE/created"
  ;;
esac
`)
	platform.MakeExecutableForTest(t, fixture, "kubectl")

	err := platform.LockedRedisPreflightForTest(t.Context(), true)
	if err == nil {
		t.Fatal("adoption must require existing Redis credentials")
	}

	writeFixture(t, fixture, "active", "")
	err = platform.LockedRedisPreflightForTest(t.Context(), false)
	if err == nil {
		t.Fatal("must not generate a replacement for a live deployment")
	}

	err = os.Remove(filepath.Join(fixture, "active"))
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		err = platform.LockedRedisPreflightForTest(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestNamedImageReleaseUsesApprovedWorkloads(t *testing.T) {
	t.Parallel()

	const declaration = `
[images.backend]
ci = { repository = "ghcr.io/example/backend" }

[workloads.api]
image = { from = "backend" }
replicas = 3

[workloads.worker]
image = { from = "backend" }
replicas = 2
`

	root := t.TempDir()
	writeFixture(t, root, "kosm.toml", declaration)
	initializeImageFixture(t, root)

	filename := filepath.Join(root, platform.LockName)
	results := filepath.Join(root, "results.json")
	first := strings.Repeat("a", 40)
	next := strings.Repeat("b", 40)
	writeBuildResult(t, root, first, strings.Repeat("a", 64))

	options := platform.CompileOptions{}
	options.Namespace = "demo"
	options.ResultsFile = results
	options.SourceRevision = first
	err := platform.Compile(t.Context(), root, filename, options)
	if err != nil {
		t.Fatal(err)
	}

	writeFixture(
		t,
		root,
		"kosm.toml",
		strings.Replace(declaration, "replicas = 3", "replicas = 9", 1),
	)
	writeBuildResult(t, root, next, strings.Repeat("b", 64))

	affected, err := platform.ReleaseImage(filename, "backend", results, first)
	if err == nil || len(affected) != 0 {
		t.Fatalf("expected release revision rejection, got %v", err)
	}

	affected, err = platform.ReleaseImage(filename, "backend", results, next)
	if err != nil || len(affected) != 2 {
		t.Fatalf("expected two workload bindings, got %v, %v", affected, err)
	}

	locked := fixtureContent(t, root, platform.LockName)
	if strings.Count(locked, "ghcr.io/example/backend@sha256:"+strings.Repeat("b", 64)) != 2 ||
		!strings.Contains(locked, `"replicas":3`) || strings.Contains(locked, `"replicas":9`) {
		t.Fatal("release changed the approved configuration or omitted an image binding")
	}
}

func writeBuildResult(t *testing.T, root, revision, digest string) {
	t.Helper()

	writeFixture(
		t,
		root,
		"results.json",
		`{"backend":{"repository":"ghcr.io/example/backend","digest":"sha256:`+
			digest+`","revision":"`+revision+`"}}`,
	)
}

func initializeImageFixture(t *testing.T, root string) {
	t.Helper()
	git := exec.CommandContext(t.Context(), "git", "init", "--quiet")
	git.Dir = root

	output, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("initialize fixture: %v: %s", err, output)
	}
}

func TestExternalOIDCClient(t *testing.T) {
	t.Parallel()

	platform.VerifyExternalOIDCClient(t)
}
