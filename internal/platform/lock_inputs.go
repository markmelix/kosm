package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

var errImageDigest = errors.New("could not resolve an immutable image digest")

func sourceFingerprint(ctx context.Context, root string, inputs []string) (string, error) {
	git := exec.CommandContext(ctx, "git")
	git.Args = append(
		git.Args,
		"--literal-pathspecs",
		"ls-files",
		"-z",
		"--cached",
		"--others",
		"--exclude-standard",
		"--",
	)
	git.Args = append(git.Args, inputs...)
	git.Dir = root

	output, err := command(git, nil)
	if err != nil {
		return "", err
	}

	files, err := os.OpenRoot(root)
	if err != nil {
		return "", fmt.Errorf("open compiler inputs: %w", err)
	}

	defer func() { _ = files.Close() }()

	hash := sha256.New()
	paths := strings.Split(string(output), "\x00")
	slices.Sort(paths)
	for _, name := range paths {
		if name == "" || filepath.Base(name) == LockName {
			continue
		}

		err := hashSource(files, hash, name)
		if err != nil {
			return "", err
		}
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashSource(root *os.Root, hash io.Writer, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("stat compiler input %s: %w", name, err)
	}

	if !info.Mode().IsRegular() {
		return nil
	}

	file, err := root.Open(name)
	if err != nil {
		return fmt.Errorf("open compiler input %s: %w", name, err)
	}

	defer func() { _ = file.Close() }()

	_, err = fmt.Fprintf(hash, "%d:%s:%d:", len(name), name, info.Size())
	if err != nil {
		return fmt.Errorf("hash compiler input path: %w", err)
	}

	_, err = io.Copy(hash, file)
	if err != nil {
		return fmt.Errorf("hash compiler input %s: %w", name, err)
	}

	return nil
}

func resolveSources(ctx context.Context, declaration *stack, filename string, refresh bool) error {
	var previous lockedPlan
	if !refresh {
		var err error
		previous, err = readLock(filename)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	for index, module := range declaration.Modules {
		source, err := module.Source.resolve(ctx, previous.Sources[module.Name])
		if err != nil {
			return fmt.Errorf("resolve source of %s: %w", module.Name, err)
		}

		declaration.Modules[index].Source = source
	}

	return nil
}

func lockImages(ctx context.Context, plan *lockedPlan, filename string, refresh bool) error {
	previous := make(map[string]string)
	if !refresh {
		lock, err := readLock(filename)
		if err == nil {
			previous = lock.Images
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	plan.Images = make(map[string]string)
	for _, object := range plan.Objects {
		err := rewriteImages(object.Object, func(ref string) (string, error) {
			if isPinnedImage(ref) {
				selector, _, _ := strings.Cut(ref, "@")
				if strings.LastIndex(selector, ":") > strings.LastIndex(selector, "/") {
					plan.Images[selector] = ref
				}

				return ref, nil
			}

			digest := plan.Images[ref]
			if digest == "" {
				digest = previous[ref]
			}

			if !strings.HasPrefix(digest, ref+"@") || !isPinnedImage(digest) {
				crane := exec.CommandContext(ctx, "crane")
				crane.Args = append(crane.Args, "digest", "--", ref)
				output, err := command(crane, nil)
				if err != nil {
					return "", fmt.Errorf("%w for %s", errImageDigest, ref)
				}

				digest = ref + "@" + strings.TrimSpace(string(output))
				if !isPinnedImage(digest) {
					return "", fmt.Errorf("%w for %s", errImageDigest, ref)
				}
			}

			plan.Images[ref] = digest

			return digest, nil
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func isPinnedImage(ref string) bool {
	name, digest, found := strings.Cut(ref, "@sha256:")

	return found && name != "" && argoChartDigest.MatchString(digest)
}

func rewriteImages(object planObject, resolve func(string) (string, error)) error {
	spec := mapping(object["spec"])

	switch object[kindKey] {
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job":
		spec = mapping(mapping(spec["template"])["spec"])
	case "CronJob":
		spec = mapping(mapping(mapping(mapping(spec["jobTemplate"])["spec"])["template"])["spec"])
	case "Pod":
	case "KosmService":
		return rewriteImage(spec, resolve)
	default:
		return nil
	}

	for _, field := range []string{"containers", "initContainers", "ephemeralContainers"} {
		for _, entry := range array(spec[field]) {
			err := rewriteImage(mapping(entry), resolve)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func rewriteImage(object planObject, resolve func(string) (string, error)) error {
	ref, ok := object["image"].(string)
	if !ok || ref == "" {
		return nil
	}

	pinned, err := resolve(ref)
	if err != nil {
		return err
	}

	object["image"] = pinned

	return nil
}
