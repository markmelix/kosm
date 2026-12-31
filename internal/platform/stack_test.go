// Package platform_test verifies platform compiler boundaries.
package platform_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/markmelix/kosm/internal/platform"
)

func TestServiceManifest(t *testing.T) {
	t.Parallel()

	const namespace = "workloads"
	const image = "registry.example/apps/hello@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	manifest, err := platform.ServiceResourceForTest("hello", image, namespace, 8080)
	if err != nil {
		t.Fatal(err)
	}

	const want = `{"apiVersion":"platform.kosm.io/v1alpha1","kind":"KosmService",` +
		`"metadata":{"name":"hello","namespace":"workloads"},"spec":{"image":"` + image + `","port":8080}}`

	if got := string(manifest); got != want || !json.Valid(manifest) {
		t.Fatalf("unexpected Kubernetes manifest: %s", got)
	}
}

func TestCheckoutPathRejectsSymlinkEscape(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()

	err := os.Symlink(outside, filepath.Join(root, "external"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = platform.CheckoutPathForTest(root, "external")
	if err == nil {
		t.Fatalf("expected checkout escape error, got %v", err)
	}
}
