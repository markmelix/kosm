package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/markmelix/kosm/internal/platform"
)

const (
	inspectCommand = "inspect"
	updateCommand  = "update"
)

type lockOptions struct {
	compile       platform.CompileOptions
	platformScope bool
	locked        bool
	explain       bool
}

func lockedCommand(command string, args []string) bool {
	switch command {
	case "render", updateCommand, inspectCommand, "resources", "diff":
		return true
	case deployCommand, statusCommand:
		return slices.Contains(args, "--locked")
	default:
		return false
	}
}

func runLockedCommand(ctx context.Context, command string, args []string) error {
	options, positional, err := parseLockOptions(command, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}

	if err != nil {
		return err
	}

	err = executeLockCommand(ctx, command, options, positional)
	if err != nil {
		return fmt.Errorf("%s stack: %w", command, err)
	}

	return nil
}

func parseLockOptions(command string, args []string) (lockOptions, []string, error) {
	var options lockOptions

	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.StringVar(&options.compile.Namespace, "namespace", "", "Target namespace")
	flags.BoolVar(&options.platformScope, "platform", false, "Use operator cluster permissions")
	flags.BoolVar(&options.locked, "locked", false, "Read the generated kosm.lock")
	flags.StringVar(
		&options.compile.RuntimePath,
		"runtime-overlay",
		"",
		"Platform runtime overlay path",
	)
	flags.StringVar(
		&options.compile.ImagePrefix,
		"image-prefix",
		"",
		"Expected image repository prefix",
	)
	flags.BoolVar(
		&options.compile.Check,
		"check",
		false,
		"Verify that the checked-in lock is current",
	)
	flags.BoolVar(
		&options.compile.Refresh,
		"refresh",
		false,
		"Resolve all mutable image tags again",
	)
	flags.BoolVar(&options.explain, "explain", false, "Display the source of the effective value")
	if len(args) > 0 && (command == inspectCommand || command == updateCommand) &&
		!strings.HasPrefix(args[0], "-") {
		value := args[0]
		args = append(append([]string{}, args[1:]...), value)
	}

	err := flags.Parse(args)
	if err != nil {
		return options, nil, fmt.Errorf("parse %s options: %w", command, err)
	}

	return options, flags.Args(), nil
}

func executeLockCommand(
	ctx context.Context,
	command string,
	options lockOptions,
	positional []string,
) error {
	switch command {
	case updateCommand, inspectCommand:
		return inspectOrUpdate(ctx, command, options, positional)
	case "render":
		if len(positional) != 0 {
			return errUsage
		}

		err := platform.Compile(ctx, ".", platform.LockName, options.compile)
		if err != nil {
			return fmt.Errorf("render lock: %w", err)
		}

		return nil
	case "resources":
		err := platform.Resources(platform.LockName, os.Stdout)
		if err != nil {
			return fmt.Errorf("sum declared resource requests: %w", err)
		}

		return nil
	default:
		return useLock(ctx, command, options, positional)
	}
}

func inspectOrUpdate(
	ctx context.Context,
	command string,
	options lockOptions,
	positional []string,
) error {
	if len(positional) != 1 {
		return errUsage
	}

	if command == inspectCommand {
		err := platform.Inspect("kosm.toml", positional[0], options.explain, os.Stdout)
		if err != nil {
			return fmt.Errorf("inspect configuration: %w", err)
		}

		return nil
	}

	if options.compile.Check || options.compile.Refresh {
		return errUsage
	}

	options.compile.RefreshComponent = positional[0]
	err := platform.Compile(ctx, ".", platform.LockName, options.compile)
	if err != nil {
		return fmt.Errorf("update lock: %w", err)
	}

	return nil
}

func useLock(ctx context.Context, command string, options lockOptions, positional []string) error {
	if !options.locked || len(positional) != 0 {
		return errUsage
	}

	scope := platform.LockScope{
		Namespace: options.compile.Namespace,
		Platform:  options.platformScope,
	}

	var err error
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
		return fmt.Errorf("use locked state: %w", err)
	}

	return nil
}
