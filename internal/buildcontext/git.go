package buildcontext

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

func ExtractRepository(root string, source io.Reader) error {
	compressed, err := gzip.NewReader(io.LimitReader(source, Limit+1))
	if err != nil {
		return fmt.Errorf("open repository archive: %w", err)
	}

	defer func() { _ = compressed.Close() }()

	bounded := &io.LimitedReader{R: compressed, N: Limit + 1}
	err = extractRepositoryFiles(root, tar.NewReader(bounded))
	if err != nil {
		return err
	}

	_, err = io.Copy(io.Discard, bounded)
	if bounded.N == 0 {
		return errContextSize
	}

	if err != nil {
		return fmt.Errorf("finish repository archive: %w", err)
	}

	return nil
}

func extractRepositoryFiles(root string, archive *tar.Reader) error {
	const maxEntries = 10000

	prefix := ""
	for count := 0; ; count++ {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("read repository archive entry: %w", err)
		}

		if count >= maxEntries {
			return errTooManyFiles
		}

		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}

		top, name, _ := strings.Cut(header.Name, "/")
		if prefix == "" {
			prefix = top
		}

		if top != prefix || !filepath.IsLocal(top) {
			return errInvalidEntry
		}

		header.Name = strings.TrimSuffix(name, "/")
		err = extractRepositoryEntry(root, header, archive)
		if err != nil {
			return err
		}
	}
}

func extractRepositoryEntry(root string, header *tar.Header, source io.Reader) error {
	if header.Typeflag == tar.TypeDir && header.Name == "" {
		return nil
	}

	if !filepath.IsLocal(header.Name) || filepath.Clean(header.Name) != header.Name ||
		strings.Contains(header.Name, "\\") {
		return errInvalidEntry
	}

	if header.Typeflag == tar.TypeDir {
		return nil
	}

	if header.Typeflag != tar.TypeReg || header.Size < 0 || header.Size > Limit {
		return errInvalidEntry
	}

	return extractFile(root, header, source)
}
