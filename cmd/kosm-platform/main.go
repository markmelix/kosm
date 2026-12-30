// Package main runs the platform reconciler.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/markmelix/kosm/internal/platform"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := platform.Run(ctx, os.Args[1:])
	cancel()
	if err != nil {
		log.Print(err)

		os.Exit(1)
	}
}
