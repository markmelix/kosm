// Package main runs the Kosm CLI and tracks service deployments through the API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

const (
	serviceRequestTimeout = 15 * time.Second
	deployCommand         = "deploy"
	openCommand           = "open"
	usage                 = "usage: kosm <login|validate|build|deploy|status|logs|open|rollback|destroy>"
)

var (
	errUsage      = errors.New(usage)
	errURLPending = errors.New("service URL is pending")
)

type commandOptions struct {
	image   string
	timeout time.Duration
}

type cli struct {
	manifest manifest
	remote   remoteClient
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:])
	stop()

	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if wantsHelp(args) {
		_, _ = fmt.Fprintln(os.Stdout, usage)

		return nil
	}

	command := args[0]
	options, err := parseOptions(command, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}

	if err != nil {
		return err
	}

	endpoint := strings.TrimRight(env("KOSM_API_URL", api.DefaultEndpoint), "/")
	if command == "login" {
		return login(ctx, endpoint)
	}

	config, err := readManifest()
	if err != nil {
		return err
	}

	if command == "validate" {
		return validate(config)
	}

	app := cli{
		manifest: config,
		remote:   remoteClient{endpoint: endpoint, token: "", useSession: true},
	}

	return app.execute(ctx, command, options)
}

func wantsHelp(args []string) bool {
	return len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h"
}

func parseOptions(command string, args []string) (commandOptions, error) {
	const defaultRolloutTimeout = 10 * time.Minute
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	var options commandOptions

	if command == deployCommand {
		flags.StringVar(&options.image, "image", "", "Prebuilt image pinned by digest")
		flags.StringVar(&options.image, "i", "", "Prebuilt image pinned by digest")
	}

	if command == deployCommand || command == "rollback" {
		flags.DurationVar(
			&options.timeout,
			"timeout",
			defaultRolloutTimeout,
			"Rollout and endpoint wait timeout",
		)
	}

	err := flags.Parse(args)
	if err != nil {
		return options, fmt.Errorf("parse %s flags: %w", command, err)
	}

	if flags.NArg() != 0 {
		return options, errUsage
	}

	return options, nil
}

func validate(config manifest) error {
	err := checkDockerfile()
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(os.Stdout, "%s: valid\n", config.Service.Name)

	return nil
}

func (c cli) execute(ctx context.Context, command string, options commandOptions) error {
	switch command {
	case "build":
		return c.printBuiltImage(ctx, os.Stdout, os.Stderr)
	case deployCommand:
		return c.deploy(ctx, options.image, options.timeout)
	case "rollback":
		return c.withService(ctx, func(service api.Service) error {
			return c.rollback(ctx, service, options.timeout)
		})
	case "status", "logs", openCommand, "destroy":
		return c.withService(ctx, func(service api.Service) error {
			return c.serviceCommand(ctx, command, service)
		})
	default:
		return errUsage
	}
}

func (c cli) withService(ctx context.Context, action func(api.Service) error) error {
	service, err := c.get(ctx)
	if err != nil {
		return err
	}

	return action(service)
}

func (c cli) get(ctx context.Context) (api.Service, error) {
	var service api.Service
	requestCtx, cancel := context.WithTimeout(ctx, serviceRequestTimeout)
	defer cancel()

	err := c.remote.json(requestCtx, http.MethodGet, c.remotePath(), nil, &service)

	return service, err
}

func (c cli) serviceCommand(ctx context.Context, command string, service api.Service) error {
	switch command {
	case "status":
		printStatus(service)
	case "logs":
		return c.streamLogs(ctx)
	case openCommand:
		return openService(ctx, service.Status.URL)
	case "destroy":
		return c.remoteDestroy(ctx)
	}

	return nil
}

func printStatus(service api.Service) {
	_, _ = fmt.Fprintf(
		os.Stdout,
		"%s: %s\nImage: %s\n",
		service.Metadata.Name,
		phase(service),
		service.Spec.Image,
	)
	if service.Metadata.Generation == service.Status.ObservedGeneration {
		_, _ = fmt.Fprintf(os.Stdout, "%s\n%s\n", service.Status.Message, service.Status.URL)
	}
}

func (c cli) streamLogs(ctx context.Context) error {
	body, err := c.remote.request(ctx, http.MethodGet, c.remotePath()+"/logs", "", nil)
	if err != nil {
		return err
	}

	defer func() { _ = body.Close() }()

	_, err = io.Copy(os.Stdout, body)
	if err != nil {
		return fmt.Errorf("stream service logs: %w", err)
	}

	return nil
}

func openService(ctx context.Context, address string) error {
	if address == "" {
		return errURLPending
	}

	command := browserCommand(ctx)
	command.Args = append(command.Args, address)

	return runBrowser(command)
}

func browserCommand(ctx context.Context) *exec.Cmd {
	switch runtime.GOOS {
	case "darwin":
		return exec.CommandContext(ctx, openCommand)
	case "windows":
		return exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler")
	default:
		return exec.CommandContext(ctx, "xdg-open")
	}
}

func runBrowser(command *exec.Cmd) error {
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr

	err := command.Run()
	if err != nil {
		return fmt.Errorf("open service URL: %w", err)
	}

	return nil
}

func phase(service api.Service) string {
	if service.Metadata.Generation != service.Status.ObservedGeneration ||
		service.Status.Phase == "" {
		return "Pending"
	}

	return service.Status.Phase
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}

	return fallback
}
