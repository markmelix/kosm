package platform

import (
	"fmt"
	"io"
	"maps"
	"slices"
)

func DiffResolutions(before, after string, output io.Writer) error {
	previous, err := readLock(before)
	if err != nil {
		return err
	}

	next, err := readLock(after)
	if err != nil {
		return err
	}

	err = compareResolutions(output, "chart", previous.Charts, next.Charts,
		func(chart chartResolution) string {
			return chart.Version + " sha256:" + chart.SHA256
		})
	if err != nil {
		return err
	}

	return compareResolutions(output, "image", previous.Artifacts, next.Artifacts,
		func(artifact artifactResolution) string {
			return artifact.Result.reference()
		})
}

func compareResolutions[T comparable](
	output io.Writer, kind string, previous, next map[string]T, describe func(T) string,
) error {
	names := make(map[string]T)
	maps.Copy(names, previous)
	maps.Copy(names, next)

	for _, name := range slices.Sorted(maps.Keys(names)) {
		old, hadOld := previous[name]
		current, hasCurrent := next[name]
		if hadOld == hasCurrent && old == current {
			continue
		}

		_, err := fmt.Fprintf(
			output,
			"%s %s: %s -> %s\n",
			kind,
			name,
			describeResolution(
				old,
				hadOld,
				describe,
			),
			describeResolution(current, hasCurrent, describe),
		)
		if err != nil {
			return fmt.Errorf("write resolution diff: %w", err)
		}
	}

	return nil
}

func describeResolution[T comparable](value T, present bool, describe func(T) string) string {
	if !present {
		return "(absent)"
	}

	return describe(value)
}
