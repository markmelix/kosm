package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

type lockedBinding struct {
	Image  string `json:"image"`
	Object string `json:"object"`
	Slot   string `json:"slot"`
}

func resolvePlanImages(
	ctx context.Context,
	root, filename string,
	declaration stack,
	plan *lockedPlan,
	options CompileOptions,
) error {
	prior, err := readLock(filename)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	plan.Artifacts, err = resolveArtifacts(ctx, root, declaration, prior, options)
	if err != nil {
		return err
	}

	err = plan.bindImages()
	if err != nil {
		return err
	}

	return nil
}

func (plan *lockedPlan) bindImages() error {
	used := make(map[string]bool)
	for _, resource := range plan.Objects {
		err := plan.bindObject(resource, used)
		if err != nil {
			return err
		}
	}

	for name := range plan.Artifacts {
		if !used[name] {
			return fmt.Errorf("%w: %s", errImageBinding, name)
		}
	}

	return nil
}

func (plan *lockedPlan) bindObject(resource lockedObject, used map[string]bool) error {
	return visitImageSlots(resource.Object, func(slot string, container planObject) error {
		ref, _ := container["image"].(string)
		marker, found := strings.CutPrefix(ref, artifactMarkerPrefix)
		if !found {
			return nil
		}

		name, _, _ := strings.Cut(marker, "@")
		name, _, _ = strings.Cut(name, ":")
		artifact, found := plan.Artifacts[name]
		if !found {
			return fmt.Errorf("%w: %s in %s", errImageBinding, name, resource.Identity)
		}

		container["image"] = artifact.Result.reference()
		used[name] = true
		plan.Bindings = append(
			plan.Bindings,
			lockedBinding{Image: name, Object: resource.Identity, Slot: slot},
		)

		return nil
	})
}

func ReleaseImage(filename, name, resultsFile, revision string) ([]string, error) {
	plan, err := readLock(filename)
	if err != nil {
		return nil, err
	}

	prior, found := plan.Artifacts[name]
	if !found || (prior.Source != imageBuildSource && prior.Source != "ci") {
		return nil, errImageBinding
	}

	results, err := readImageResults(resultsFile)
	if err != nil {
		return nil, err
	}

	result := results[name]
	if !validBuildResult(result, prior.Result.Repository, revision) {
		return nil, errImageResult
	}

	affected, err := plan.replaceBoundImage(name, prior.Result.reference(), result.reference())
	if err != nil {
		return nil, err
	}

	prior.Result = result
	plan.Artifacts[name] = prior
	err = saveLock(filename, plan, false)
	if err != nil {
		return nil, err
	}

	return affected, nil
}

func (plan *lockedPlan) replaceBoundImage(name, previous, next string) ([]string, error) {
	var affected []string
	for _, binding := range plan.Bindings {
		if binding.Image != name {
			continue
		}

		index := slices.IndexFunc(
			plan.Objects,
			func(object lockedObject) bool { return object.Identity == binding.Object },
		)
		if index < 0 {
			return nil, errImageBinding
		}

		err := replaceImageSlot(plan.Objects[index].Object, binding.Slot, previous, next)
		if err != nil {
			return nil, fmt.Errorf("%w: %s %s", err, binding.Object, binding.Slot)
		}

		affected = append(affected, binding.Object+" "+binding.Slot)
	}

	if len(affected) == 0 {
		return nil, errImageBinding
	}

	return affected, nil
}

func replaceImageSlot(object planObject, slot, previous, next string) error {
	found := false
	err := visitImageSlots(object, func(candidate string, container planObject) error {
		if candidate != slot {
			return nil
		}

		if found || container["image"] != previous {
			return errImageBinding
		}

		container["image"] = next
		found = true

		return nil
	})
	if err != nil {
		return err
	}

	if !found {
		return errImageBinding
	}

	return nil
}
