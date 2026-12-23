package main

import (
	"errors"
	"strings"
	"testing"
)

func TestBuildStream(t *testing.T) {
	t.Parallel()

	want := "registry.example/demo@sha256:" + strings.Repeat("a", 64)
	input := "{\"type\":\"log\",\"value\":\"building\\n\"}\n" +
		"{\"type\":\"image\",\"value\":\"" + want + "\"}\n"
	var progress strings.Builder

	image, err := readBuildStream(strings.NewReader(input), &progress, "demo")
	if err != nil || image != want || progress.String() != "building\n" {
		t.Fatalf("image=%q progress=%q err=%v", image, progress.String(), err)
	}
}

func TestBuildStreamRequiresImage(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		input string
		want  error
	}{
		{input: "{\"type\":\"log\",\"value\":\"building\"}\n", want: errBuildInterrupted},
		{input: "{\"type\":\"error\",\"value\":\"builder failed\"}\n", want: errBuildRejected},
		{input: "{\"type\":\"image\",\"value\":\"registry.example/demo:latest\"}\n", want: errBuildEvent},
	} {
		var progress strings.Builder
		image, err := readBuildStream(strings.NewReader(test.input), &progress, "demo")
		if image != "" || !errors.Is(err, test.want) {
			t.Fatalf("got image=%q err=%v, want %v", image, err, test.want)
		}
	}
}

func TestDeployCommitFlags(t *testing.T) {
	t.Parallel()

	for _, flag := range []string{"--commit"} {
		options, err := parseOptions(deployCommand, []string{flag, "commit"})
		if err != nil || options.commit != "commit" {
			t.Fatalf("%s gave commit=%q err=%v", flag, options.commit, err)
		}
	}
}
