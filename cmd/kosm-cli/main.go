package main

import (
	"context"
	"encoding/json"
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

const defaultRegistry = "harbor.socrat.alchemmist.xyz/kosm"

type cli struct {
	namespace string
	registry  string
	platform  string
	manifest  manifest
	remote    *remoteClient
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

	app := cli{
		namespace: env("KOSM_NAMESPACE", "kosm-test"),
		registry:  strings.TrimSuffix(env("KOSM_IMAGE_PREFIX", defaultRegistry), "/"),
		platform:  env("KOSM_BUILD_PLATFORM", "linux/amd64"),
		manifest:  config,
	}
	if args[0] != "validate" && os.Getenv("KOSM_LEGACY") != "1" {
		token, err := loadSession(endpoint)
		if err != nil {
			return err
		}
		app.remote = &remoteClient{endpoint: endpoint, token: token}
	}

	switch args[0] {
	case "validate":
		if err := checkDockerfile(); err != nil {
			return err
		}
		fmt.Printf("%s: valid\n", config.Service.Name)
		return nil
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
	if c.remote != nil {
		var service api.Service
		requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		err := c.remote.json(requestCtx, http.MethodGet, c.remotePath(), nil, &service)
		return service, err
	}

	out, err := c.kubectl(
		ctx,
		"get",
		api.Resource+".platform.kosm.io",
		c.manifest.Service.Name,
		"-o",
		"json",
	)
	if err != nil {
		return api.Service{}, err
	}

	var service api.Service
	err = json.Unmarshal(out, &service)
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
		if c.remote != nil {
			body, err := c.remote.request(ctx, http.MethodGet, c.remotePath()+"/logs", "", nil)
			if err != nil {
				return err
			}
			defer body.Close()
			_, err = io.Copy(os.Stdout, body)
			return err
		}

		return stream(
			ctx,
			"kubectl",
			"-n",
			c.namespace,
			"logs",
			"-l",
			api.OwnerLabel+"="+service.Metadata.UID,
			"--all-containers=true",
			"--prefix=true",
			"--tail=100",
			"-f",
		)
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
		if c.remote != nil {
			return c.remoteDestroy(ctx)
		}

		return stream(
			ctx,
			"kubectl",
			"-n",
			c.namespace,
			"delete",
			api.Resource+".platform.kosm.io",
			service.Metadata.Name,
			"--cascade=foreground",
			"--timeout=2m",
		)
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

func (c cli) kubectl(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "kubectl", append([]string{"-n", c.namespace}, args...)...)
	command.Stderr = os.Stderr
	return command.Output()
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
