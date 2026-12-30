package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"

	"github.com/markmelix/kosm/internal/platform"
)

func lockedCommand(command string, args []string) bool {
	return command == "render" || command == "diff" ||
		((command == deployCommand || command == statusCommand) && slices.Contains(args, "--locked"))
}

func runLockedCommand(ctx context.Context, command string, args []string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	namespace := flags.String("namespace", "", "Target namespace")
	platformScope := flags.Bool("platform", false, "Use operator cluster permissions")
	locked := flags.Bool("locked", false, "Read the generated kosm.lock")
	runtime := flags.String("runtime-overlay", "", "Platform runtime overlay path")
	imagePrefix := flags.String("image-prefix", "", "Expected image repository prefix")
	check := flags.Bool("check", false, "Verify that the checked-in lock is current")
	refresh := flags.Bool("refresh", false, "Resolve all mutable image tags again")
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("parse %s options: %w", command, err)
	}

	if flags.NArg() != 0 {
		return errUsage
	}

	if command == "render" {
		err = platform.Compile(ctx, ".", platform.LockName, platform.CompileOptions{
			Namespace:   *namespace,
			RuntimePath: *runtime,
			ImagePrefix: *imagePrefix,
			Check:       *check,
			Refresh:     *refresh,
		})
		if err != nil {
			return fmt.Errorf("render lock: %w", err)
		}

		return nil
	}

	if !*locked {
		return errUsage
	}

	scope := platform.LockScope{Namespace: *namespace, Platform: *platformScope}
	switch command {
	case deployCommand:
		err = platform.DeployLock(ctx, platform.LockName, scope)
	case "diff":
		err = platform.DiffLock(ctx, platform.LockName, scope)
	case statusCommand:
		err = platform.StatusLock(ctx, platform.LockName, scope)
	default:
		return errUsage
	}
	if err != nil {
		return fmt.Errorf("%s locked stack: %w", command, err)
	}

	return nil
}
