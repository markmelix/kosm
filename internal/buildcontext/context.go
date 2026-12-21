// Package buildcontext packages and extracts the source archive used for remote builds.
package buildcontext

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

const (
	executableBits  = 0o111
	privateDirMode  = 0o700
	privateFileMode = 0o600
)

const (
	limitMiB = 32
	Limit    = limitMiB << 20
)

var (
	errUnsupportedFile = errors.New("build context supports regular files and directories only")
	errContextSize     = errors.New("build context exceeds size limit")
	errTooManyFiles    = errors.New("build context contains too many files")
	errInvalidEntry    = errors.New("invalid build context entry")
)

func Write(output io.Writer, root string) error {
	matcher, err := ignoreMatcher(root)
	if err != nil {
		return err
	}

	archive := tar.NewWriter(&limitedWriter{output: output, remaining: Limit})
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}

		if entry.IsDir() && entry.Name() == ".git" {
			return filepath.SkipDir
		}

		if entry.IsDir() || entry.Name() == ".git" {
			return nil
		}

		excluded, err := matcher.MatchesOrParentMatches(name)
		if err != nil || excluded && name != "Dockerfile" && name != ".dockerignore" {
			return err
		}

		return addFile(archive, path, filepath.ToSlash(name), entry)
	})
	if err != nil {
		return err
	}

	return archive.Close()
}

func ignoreMatcher(root string) (*patternmatcher.PatternMatcher, error) {
	file, err := os.Open(filepath.Join(root, ".dockerignore"))
	if errors.Is(err, os.ErrNotExist) {
		return patternmatcher.New(nil)
	}

	if err != nil {
		return nil, err
	}

	defer file.Close()

	patterns, err := ignorefile.ReadAll(file)
	if err != nil {
		return nil, err
	}

	return patternmatcher.New(patterns)
}

func addFile(archive *tar.Writer, path, name string, entry fs.DirEntry) error {
	if !entry.Type().IsRegular() {
		return fmt.Errorf("%w: %s", errUnsupportedFile, name)
	}

	file, err := os.Open(path)
	if err != nil {
		return err
	}

	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}

	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}

	header.Name = name
	if err := archive.WriteHeader(header); err != nil {
		return err
	}

	_, err = io.CopyN(archive, file, header.Size)

	return err
}

type limitedWriter struct {
	output    io.Writer
	remaining int
}

func (w *limitedWriter) Write(data []byte) (int, error) {
	if len(data) > w.remaining {
		return 0, fmt.Errorf("%w of %d MiB", errContextSize, limitMiB)
	}

	n, err := w.output.Write(data)
	w.remaining -= n

	return n, err
}

func Extract(root string, input io.Reader) error {
	archive := tar.NewReader(input)

	for count := 0; ; count++ {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		if count >= 10000 {
			return errTooManyFiles
		}

		if !filepath.IsLocal(header.Name) || strings.Contains(header.Name, "\\") ||
			header.Typeflag != tar.TypeReg ||
			header.Size < 0 ||
			header.Size > Limit {
			return errInvalidEntry
		}

		if err := extractFile(root, header, archive); err != nil {
			return err
		}
	}
}

func extractFile(root string, header *tar.Header, source io.Reader) error {
	target := filepath.Join(root, header.Name)
	err := os.MkdirAll(filepath.Dir(target), privateDirMode)
	if err != nil {
		return err
	}

	dir, err := os.OpenRoot(root)
	if err != nil {
		return fmt.Errorf("open build context root: %w", err)
	}

	defer func() { _ = dir.Close() }()
	file, err := dir.OpenFile(
		header.Name,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL,
		privateFileMode|os.FileMode(header.Mode&executableBits),
	)
	if err != nil {
		return err
	}

	defer file.Close()

	_, err = io.Copy(file, source)

	return err
}
