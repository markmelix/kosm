// Package platform reconciles an operator-owned Kosm stack from Git.
package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
)

var errUsage = errors.New(
	"usage: kosm-platform <sync|check|adopt|check-adoption> | kosm-platform validate <kosm.toml>" +
		" | kosm-platform argo-values <kosm.toml>",
)

func Run(ctx context.Context, args []string) error {
	switch {
	case len(args) == 1 && slices.Contains(
		[]applyMode{syncMode, checkMode, adoptMode, checkAdoptMode}, applyMode(args[0]),
	):
		return syncStack(ctx, settings{
			repository:       os.Getenv("KOSM_STACK_REPOSITORY"),
			branch:           os.Getenv("KOSM_STACK_BRANCH"),
			namespace:        os.Getenv("KOSM_STACK_NAMESPACE"),
			imagePrefix:      os.Getenv("KOSM_STACK_IMAGE_PREFIX"),
			runtimePath:      os.Getenv("KOSM_STACK_RUNTIME_PATH"),
			expectedRevision: os.Getenv("KOSM_STACK_EXPECTED_REVISION"),
			adoptionPlan:     os.Getenv("KOSM_STACK_ADOPTION_PLAN"),
			offline:          false,
			requireLock:      os.Getenv("KOSM_STACK_REQUIRE_LOCK") == "true",
		}, applyMode(args[0]))
	case len(args) == 2 && args[0] == "argo-values":
		return writeArgoValues(args[1])
	case len(args) == 2 && args[0] == "validate":
		_, err := readStack(args[1], os.Getenv("KOSM_STACK_IMAGE_PREFIX"))
		if err != nil {
			return err
		}

		_, err = fmt.Fprintln(os.Stdout, "Stack declaration is valid")
		if err != nil {
			return fmt.Errorf("write validation result: %w", err)
		}

		return nil
	default:
		return errUsage
	}
}

func writeArgoValues(path string) error {
	config, err := readStack(path, "")
	if err != nil {
		return err
	}

	for _, component := range config.Modules {
		if component.Name == argoCD {
			err = json.NewEncoder(os.Stdout).Encode(component.ArgoValues)
			if err != nil {
				return fmt.Errorf("write Argo CD values: %w", err)
			}

			return nil
		}
	}

	return errInvalidModule
}
