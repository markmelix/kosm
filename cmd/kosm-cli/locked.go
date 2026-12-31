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
	diffCommand         = "diff"
	inspectCommand      = "inspect"
	updateCommand       = "update"
	releaseImageCommand = "release-image"
	buildImageCommand   = "build-image"
)

type lockOptions struct {
	output        string
	previousLock  string
	all           bool
	compile       platform.CompileOptions
	platformScope bool
	locked        bool
	explain       bool
}

func lockedCommand(command string, args []string) bool {
	switch command {
	case "render",
		updateCommand,
		inspectCommand,
		"resources",
		diffCommand,
		releaseImageCommand,
		buildImageCommand:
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
	flags.StringVar(&options.compile.ResultsFile, "results", "", "Path to named CI image results")
	flags.StringVar(
		&options.compile.SourceRevision,
		"revision",
		"",
		"Expected source revision in build results",
	)
	flags.StringVar(&options.output, "output", "", "Destination for the build result JSON")
	flags.StringVar(
		&options.previousLock,
		"from-lock",
		"",
		"Compare dependency resolutions against this lock",
	)
	flags.BoolVar(&options.all, "all", false, "Update all mutable dependency selectors")
	args = moveLockArgument(command, args)

	err := flags.Parse(args)
	if err != nil {
		return options, nil, fmt.Errorf("parse %s options: %w", command, err)
	}

	return options, flags.Args(), nil
}

func moveLockArgument(command string, args []string) []string {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return args
	}

	switch command {
	case updateCommand, inspectCommand, releaseImageCommand, buildImageCommand:
		return append(append([]string{}, args[1:]...), args[0])
	default:
		return args
	}
}

func executeLockCommand(
	ctx context.Context,
	command string,
	options lockOptions,
	positional []string,
) error {
	switch command {
	case buildImageCommand, releaseImageCommand:
		return runImageCommand(ctx, command, options, positional)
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
	if (options.all && (command != updateCommand || len(positional) != 0)) ||
		(!options.all && len(positional) != 1) {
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

	if options.all {
		options.compile.Refresh = true
	} else {
		options.compile.RefreshComponent = positional[0]
	}
	err := platform.Compile(ctx, ".", platform.LockName, options.compile)
	if err != nil {
		return fmt.Errorf("update lock: %w", err)
	}

	return nil
}

func useLock(ctx context.Context, command string, options lockOptions, positional []string) error {
	if command == diffCommand && options.previousLock != "" && len(positional) == 0 {
		err := platform.DiffResolutions(options.previousLock, platform.LockName, os.Stdout)
		if err != nil {
			return fmt.Errorf("compare lock resolutions: %w", err)
		}

		return nil
	}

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
	case diffCommand:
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

func runImageCommand(
	ctx context.Context,
	command string,
	options lockOptions,
	positional []string,
) error {
	if len(positional) != 1 {
		return errUsage
	}

	if command == buildImageCommand {
		if options.output == "" {
			return errUsage
		}

		err := platform.BuildImage(
			ctx,
			".",
			positional[0],
			options.compile.ImagePrefix,
			options.output,
		)
		if err != nil {
			return fmt.Errorf("build image: %w", err)
		}

		return nil
	}

	if options.compile.ResultsFile == "" || options.compile.SourceRevision == "" {
		return errUsage
	}

	affected, err := platform.ReleaseImage(
		platform.LockName,
		positional[0],
		options.compile.ResultsFile,
		options.compile.SourceRevision,
	)
	if err != nil {
		return fmt.Errorf("release image: %w", err)
	}

	for _, workload := range affected {
		_, err = fmt.Fprintln(os.Stdout, workload)
		if err != nil {
			return fmt.Errorf("write affected workload: %w", err)
		}
	}

	return nil
}
