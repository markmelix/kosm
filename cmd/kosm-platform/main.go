// Package main reconciles an operator-owned Kosm stack from Git.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
)

var errUsage = errors.New(
	"usage: kosm-platform sync | kosm-platform check | kosm-platform validate <kosm.toml>",
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	cancel()
	if err != nil {
		log.Print(err)

		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	switch {
	case len(args) == 1 && (args[0] == "sync" || args[0] == "check"):
		return syncStack(ctx, settings{
			repository:  os.Getenv("KOSM_STACK_REPOSITORY"),
			branch:      os.Getenv("KOSM_STACK_BRANCH"),
			namespace:   os.Getenv("KOSM_STACK_NAMESPACE"),
			imagePrefix: os.Getenv("KOSM_STACK_IMAGE_PREFIX"),
		}, args[0] == "check")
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
