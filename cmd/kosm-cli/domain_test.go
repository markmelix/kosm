package main

import (
	"strings"
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestDomainInstructionColors(t *testing.T) {
	t.Parallel()

	var instructions api.DomainInstructions
	instructions.TXTName = "_kosm.example.org"
	instructions.TXTValue = "example-token"

	plain := formatDomainInstructions(instructions, false)
	if !strings.HasSuffix(plain, "\n_kosm.example.org  TXT  example-token") {
		t.Fatalf("unexpected plain instructions: %q", plain)
	}

	colored := formatDomainInstructions(instructions, true)
	if !strings.HasSuffix(
		colored,
		"\n\x1b[38;5;141m_kosm\x1b[0m.example.org  \x1b[35mTXT\x1b[0m  \x1b[96mexample-token\x1b[0m",
	) {
		t.Fatalf("unexpected colored instructions: %q", colored)
	}
}
