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

const serviceRequestTimeout = 15 * time.Second

type cli struct {
	manifest manifest
	remote   remoteClient
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	const usage = "Usage: kosm <login|validate|deploy|status|logs|open|rollback|destroy>"

	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(usage)
		return nil
	}

	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var image string
	var timeout time.Duration
	if args[0] == "deploy" {
		flags.StringVar(&image, "image", "", "Prebuilt image pinned by digest")
	}
	if args[0] == "deploy" || args[0] == "rollback" {
		flags.DurationVar(&timeout, "timeout", 10*time.Minute, "Rollout and endpoint wait timeout")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}

	endpoint := strings.TrimRight(env("KOSM_API_URL", api.DefaultEndpoint), "/")
	if args[0] == "login" {
		return login(ctx, endpoint)
	}

	config, err := readManifest()
	if err != nil {
		return err
	}

	if args[0] == "validate" {
		if err := checkDockerfile(); err != nil {
			return err
		}
		fmt.Printf("%s: valid\n", config.Service.Name)
		return nil
	}

	token, err := loadSession(endpoint)
	if err != nil {
		return err
	}
	app := cli{manifest: config, remote: remoteClient{endpoint: endpoint, token: token}}

	switch args[0] {
	case "deploy":
		return app.deploy(ctx, image, timeout)
	case "rollback":
		return app.withService(ctx, func(service api.Service) error {
			return app.rollback(ctx, service, timeout)
		})
	case "status", "logs", "open", "destroy":
		return app.withService(ctx, func(service api.Service) error {
			return app.serviceCommand(ctx, args[0], service)
		})
	default:
		return errors.New(usage)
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
		fmt.Printf("%s: %s\nImage: %s\n", service.Metadata.Name, phase(service), service.Spec.Image)
		if service.Metadata.Generation == service.Status.ObservedGeneration {
			fmt.Printf("%s\n%s\n", service.Status.Message, service.Status.URL)
		}
	case "logs":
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
	case "open":
		if service.Status.URL == "" {
			return errors.New("Service URL is pending")
		}
		program := "xdg-open"
		if runtime.GOOS == "darwin" {
			program = "open"
		}
		return stream(ctx, program, service.Status.URL)
	case "destroy":
		return c.remoteDestroy(ctx)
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

func stream(ctx context.Context, program string, args ...string) error {
	command := exec.CommandContext(ctx, program, args...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	return command.Run()
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
