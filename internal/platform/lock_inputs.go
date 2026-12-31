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

var (
	errIrregularInput   = errors.New("lock input is not a regular file")
	errImageDigest      = errors.New("could not resolve an immutable image digest")
	errRefreshComponent = errors.New("requested update component does not exist")
)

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
		return fmt.Errorf("%w: %s", errIrregularInput, name)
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

func resolveSources(
	ctx context.Context,
	declaration *stack,
	filename string,
	options CompileOptions,
) error {
	var previous lockedPlan
	if !options.Refresh {
		var err error
		previous, err = readLock(filename)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	if options.RefreshComponent != "" &&
		declaration.Services[options.RefreshComponent].Image == "" &&
		declaration.Images[options.RefreshComponent] == (imageDefinition{}) &&
		declaration.Workloads[options.RefreshComponent].Image == (imageSelection{}) &&
		!slices.ContainsFunc(declaration.Modules, func(module module) bool {
			return module.Instance == options.RefreshComponent
		}) {
		return fmt.Errorf("%w: %s", errRefreshComponent, options.RefreshComponent)
	}

	for index, module := range declaration.Modules {
		prior := previous.Sources[module.Name]
		if module.Instance == options.RefreshComponent && options.RefreshComponent != "" {
			prior = chartSource{}
		}

		source, err := module.Source.resolve(ctx, prior)
		if err != nil {
			return fmt.Errorf("resolve source of %s: %w", module.Name, err)
		}

		declaration.Modules[index].Source = source
	}

	return nil
}

func lockImages(
	ctx context.Context,
	plan *lockedPlan,
	filename string,
	options CompileOptions,
) error {
	previous := make(map[string]string)
	if !options.Refresh {
		lock, err := readLock(filename)
		if err == nil {
			previous = lock.Images
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	for _, object := range plan.Objects {
		if options.RefreshComponent == "" || object.Component != options.RefreshComponent {
			continue
		}

		err := rewriteImages(object.Object, func(ref string) (string, error) {
			if !isPinnedImage(ref) {
				delete(previous, ref)
			}

			return ref, nil
		})
		if err != nil {
			return err
		}
	}

	plan.Images = make(map[string]string)
	for _, object := range plan.Objects {
		err := rewriteImages(object.Object, func(ref string) (string, error) {
			return resolveImage(ctx, ref, plan.Images, previous)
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
	return visitImageSlots(object, func(_ string, container planObject) error {
		return rewriteImage(container, resolve)
	})
}

func visitImageSlots(object planObject, visit func(string, planObject) error) error {
	spec := mapping(object["spec"])

	switch object[kindKey] {
	case deploymentKind, statefulSetKind, "DaemonSet", "ReplicaSet", "Job":
		spec = mapping(mapping(spec["template"])["spec"])
	case "CronJob":
		spec = mapping(mapping(mapping(mapping(spec["jobTemplate"])["spec"])["template"])["spec"])
	case "Pod":
	case "KosmService":
		return visit("service", spec)
	default:
		return nil
	}

	for _, field := range []string{"containers", "initContainers", "ephemeralContainers"} {
		for _, entry := range array(spec[field]) {
			container := mapping(entry)
			name, _ := container["name"].(string)
			err := visit(field+"/"+name, container)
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

func resolveImage(
	ctx context.Context,
	ref string,
	images, previous map[string]string,
) (string, error) {
	if isPinnedImage(ref) {
		selector, _, _ := strings.Cut(ref, "@")
		if strings.LastIndex(selector, ":") > strings.LastIndex(selector, "/") {
			images[selector] = ref
		}

		return ref, nil
	}

	digest := images[ref]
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

	images[ref] = digest

	return digest, nil
}
