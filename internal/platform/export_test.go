package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ServiceResourceForTest(name, image, namespace string, port int) ([]byte, error) {
	resources, err := appendServices(
		nil,
		map[string]service{name: {Enabled: nil, Image: image, Port: port}},
		namespace,
	)
	if err != nil {
		return nil, err
	}

	return resources[0].data, nil
}

func CheckoutPathForTest(root, path string) (string, error) {
	return checkoutPath(root, path)
}

func VerifyPinnedChartForTest(ctx context.Context, t *testing.T, fixture string) {
	t.Helper()

	var settings argoSettings
	settings.ChartVersion = "10.20.14"
	settings.ChartSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(settings.ChartVersion)))

	var argo module
	argo.Argo = &settings

	before, err := renderArgo(ctx, argo, true)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(fixture, "index"), []byte("10.21.0"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	after, err := renderArgo(ctx, argo, true)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("expected the pinned chart output after adding a new release: %v", err)
	}

	settings.ChartSHA256 = strings.Repeat("0", 64)
	_, err = renderArgo(ctx, argo, true)
	if !errors.Is(err, errChartArchiveDigest) {
		t.Fatalf("expected archive digest rejection, got %v", err)
	}
}

func MakeExecutableForTest(t *testing.T, root, filename string) {
	t.Helper()

	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()

	file, err := dir.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()

	err = file.Chmod(0o700)
	if err != nil {
		t.Fatal(err)
	}
}

func ExternalChartValuesForTest(dir, namespace string) (string, any, error) {
	var parent module
	parent.Name = "attached"
	parent.Namespace = namespace
	parent.Source.Declaration = "kosm.toml"
	parent.Source.Component = "site"

	resolved, err := externalChartModule(dir, parent)
	if err != nil {
		return "", nil, err
	}

	return resolved.Name, resolved.ChartSettings["replicas"], nil
}

func LockedRedisPreflightForTest(ctx context.Context, adopt bool) error {
	if adopt {
		return preflightLockedRedis(ctx, adoptMode)
	}

	return preflightLockedRedis(ctx, syncMode)
}
