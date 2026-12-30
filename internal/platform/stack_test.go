package platform

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestServiceManifest(t *testing.T) {
	t.Parallel()

	const namespace = "workloads"
	const image = "registry.example/apps/hello@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	input := map[string]service{"hello": {Enabled: nil, Image: image, Port: 8080}}
	manifests, err := appendServices(nil, input, namespace)
	if err != nil {
		t.Fatal(err)
	}

	const want = `{"apiVersion":"platform.kosm.io/v1alpha1","kind":"KosmService",` +
		`"metadata":{"name":"hello","namespace":"workloads"},"spec":{"image":"` + image + `","port":8080}}`

	if got := string(manifests[0].data); got != want || !json.Valid(manifests[0].data) {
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

	_, err = checkoutPath(root, "external")
	if !errors.Is(err, errCheckoutPath) {
		t.Fatalf("expected checkout escape error, got %v", err)
	}
}
