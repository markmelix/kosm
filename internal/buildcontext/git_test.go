package buildcontext_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/markmelix/kosm/internal/buildcontext"
)

func TestExtractGitHubArchive(t *testing.T) {
	t.Parallel()

	const content = "FROM scratch\n"
	root := t.TempDir()
	data := repositoryArchive(t, "owner-project-abcd/Dockerfile", content)
	err := buildcontext.ExtractRepository(root, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}

	file, err := os.ReadFile(filepath.Clean(filepath.Join(root, "Dockerfile")))
	if err != nil || string(file) != content {
		t.Fatalf("read extracted Dockerfile: %q, %v", file, err)
	}
}

func TestRejectRepositoryArchiveTraversal(t *testing.T) {
	t.Parallel()

	data := repositoryArchive(t, "owner-project-abcd/../Dockerfile", "")
	err := buildcontext.ExtractRepository(t.TempDir(), bytes.NewReader(data))
	if err == nil {
		t.Fatal("repository archive escaped the project root")
	}
}

func repositoryArchive(t *testing.T, path, content string) []byte {
	t.Helper()

	var data bytes.Buffer
	compressed := gzip.NewWriter(&data)
	archive := tar.NewWriter(compressed)
	var global tar.Header
	global.Name = "pax_global_header"
	global.Typeflag = tar.TypeXGlobalHeader
	global.PAXRecords = map[string]string{"comment": "ab12"}
	err := archive.WriteHeader(&global)
	if err != nil {
		t.Fatal(err)
	}

	var file tar.Header
	file.Name = path
	file.Typeflag = tar.TypeReg
	file.Mode = 0o644
	file.Size = int64(len(content))
	err = archive.WriteHeader(&file)
	if err != nil {
		t.Fatal(err)
	}

	_, err = archive.Write([]byte(content))
	if err != nil {
		t.Fatal(err)
	}

	err = archive.Close()
	if err != nil {
		t.Fatal(err)
	}

	err = compressed.Close()
	if err != nil {
		t.Fatal(err)
	}

	return data.Bytes()
}
