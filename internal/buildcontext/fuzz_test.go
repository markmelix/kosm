package buildcontext

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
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
		header := tar.Header{Name: name, Size: int64(len(payload)), Typeflag: tar.TypeReg}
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
		err = Extract(root, &source)
		if missing > 0 {
			if err == nil {
				t.Fatal("Accepted a truncated file")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		actual, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(actual, payload) {
			t.Fatal("Extracted payload differs from input")
		}
	})
}
