// Package buildcontext_test exercises build context extraction with generated inputs.
package buildcontext_test

import (
	"archive/tar"
	"bytes"
	"io/fs"
	"os"
	"testing"

	"github.com/markmelix/kosm/internal/buildcontext"
)

func FuzzExtract(f *testing.F) {
	f.Add([]byte("hello"), uint16(0))
	f.Add([]byte("hello"), uint16(3))
	f.Add([]byte{}, uint16(0))
	f.Fuzz(func(t *testing.T, payload []byte, trim uint16) {
		const maxPayload = 64 << 10
		if len(payload) > maxPayload {
			t.Skip()
		}

		const name = "src/input"
		var source bytes.Buffer
		archive := tar.NewWriter(&source)
		var header tar.Header
		header.Name = name
		header.Size = int64(len(payload))
		header.Typeflag = tar.TypeReg
		err := archive.WriteHeader(&header)
		if err != nil {
			t.Fatal(err)
		}

		start := source.Len()
		_, err = archive.Write(payload)
		if err != nil {
			t.Fatal(err)
		}

		err = archive.Close()
		if err != nil {
			t.Fatal(err)
		}

		missing := min(int(trim), len(payload))
		if missing > 0 {
			source.Truncate(start + len(payload) - missing)
		}

		root := t.TempDir()
		err = buildcontext.Extract(root, &source)
		if missing > 0 {
			if err == nil {
				t.Fatal("Accepted a truncated file")
			}

			return
		}

		if err != nil {
			t.Fatal(err)
		}

		actual, err := fs.ReadFile(os.DirFS(root), name)
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(actual, payload) {
			t.Fatal("Extracted payload differs from input")
		}
	})
}
