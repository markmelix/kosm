package buildcontext

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDockerIgnoreRoundTrip(t *testing.T) {
	root := t.TempDir()

	for name, content := range map[string]string{
		"Dockerfile":    "FROM scratch\nCOPY src/ /\n",
		".dockerignore": "*\n!src/hello\n",
		"src/hello":     "Hello world",
		"credentials":   "excluded",
		".git/index":    "excluded",
	} {
		path := filepath.Join(root, name)
		err := os.MkdirAll(filepath.Dir(path), privateDirMode)
		if err != nil {
			t.Fatal(err)
		}

		err = os.WriteFile(path, []byte(content), privateFileMode)
		if err != nil {
			t.Fatal(err)
		}
	}

	var context bytes.Buffer
	if err := Write(&context, root); err != nil {
		t.Fatal(err)
	}

	output := t.TempDir()
	if err := Extract(output, &context); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"Dockerfile", ".dockerignore", "src/hello"} {
		if _, err := os.Stat(filepath.Join(output, name)); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range []string{"credentials", ".git"} {
		if _, err := os.Stat(filepath.Join(output, name)); !os.IsNotExist(err) {
			t.Fatalf("Unexpected entry %s: %v", name, err)
		}
	}
}

func TestRejectUnsafeArchiveEntries(t *testing.T) {
	for _, header := range []tar.Header{
		{Name: "../invalid", Typeflag: tar.TypeReg},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "file"},
	} {
		t.Run(header.Name, func(t *testing.T) {
			var source bytes.Buffer
			archive := tar.NewWriter(&source)
			if err := archive.WriteHeader(&header); err != nil {
				t.Fatal(err)
			}

			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}

			if err := Extract(t.TempDir(), &source); err == nil {
				t.Fatal("Unsafe entry was accepted")
			}
		})
	}
}
