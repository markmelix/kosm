// Package integration_test checks Kosm components against a disposable Kubernetes fixture.
package integration_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestIntegration(t *testing.T) {
	cluster := os.Getenv("KOSM_TEST_CLUSTER")
	if cluster == "" {
		config := os.Getenv("KOSM_TEST_KUBECONFIG")
		if config == "" {
			t.Skip(
				"use just test-integration or select a disposable fixture with KOSM_TEST_KUBECONFIG",
			)
		}

		if !filepath.IsAbs(config) || len(filepath.SplitList(config)) != 1 {
			t.Fatal("KOSM_TEST_KUBECONFIG must select one absolute config path")
		}

		t.Setenv("KUBECONFIG", config)
	} else {
		provision(t, cluster)
	}

	t.Run("API", testAPI)
	t.Run("RejectWrongRepository", testWrongRepository)
	t.Run("ServiceLifecycle", testServiceLifecycle)
	if cluster != "" {
		t.Run("GitManagedPlatform", testPlatform)
	}
}

func TestE2E(t *testing.T) {
	cluster := os.Getenv("KOSM_TEST_CLUSTER")
	if cluster == "" || os.Getenv("KOSM_TEST_SUITE") != "e2e" {
		t.Skip("use just test-e2e")
	}

	provision(t, cluster)

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "run.sh")
	cmd.Dir = "../e2e"
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

func provision(t *testing.T, cluster string) {
	t.Helper()
	if os.Getenv("KUBECONFIG") == "" ||
		run(t, "kubectl", "config", "current-context") != "kind-"+cluster {
		t.Fatal("expected isolated kind context")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()

	registry, err := testcontainers.Run(ctx, "registry:2.8.3",
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
			host.NetworkMode = container.NetworkMode("container:" + cluster + "-control-plane")
		}),
		testcontainers.WithEnv(map[string]string{"REGISTRY_HTTP_ADDR": "127.0.0.1:5000"}),
		testcontainers.WithWaitStrategy(wait.ForLog("listening on 127.0.0.1:5000")),
	)
	testcontainers.CleanupContainer(t, registry)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { reportFailures(t) })

	cmd := exec.CommandContext(ctx, "bash", "install.sh")
	cmd.Dir = "../environment"
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, command string, args ...string) string {
	t.Helper()

	return input(t, "", command, args...)
}

func input(t *testing.T, stdin, command string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v", command, args, err)
	}

	return strings.TrimSpace(string(data))
}

func kube(t *testing.T, args ...string) string {
	t.Helper()

	return run(t, "kubectl", append([]string{"-n", "kosm-test"}, args...)...)
}

func reportFailures(t *testing.T) {
	if !t.Failed() {
		return
	}

	commands := [][]string{
		{"get", "pods", "-o", "wide"},
		{"get", "events", "--sort-by=.lastTimestamp"},
		{"logs", "deployment/kosm-controller"},
		{"logs", "deployment/kosm-api"},
		{"logs", "dex"},
		{"logs", "keycloak"},
		{"logs", "buildkit"},
	}

	for _, args := range commands {
		options := []string{"--request-timeout=5s", "-n", "kosm-test"}
		data, _ := exec.Command("kubectl", append(options, args...)...).CombinedOutput()
		t.Log(string(data))
	}
}
