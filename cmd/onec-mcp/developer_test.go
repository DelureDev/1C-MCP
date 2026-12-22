package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDevProfileOptIn(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"help"}, nil, &out); err != nil || !strings.Contains(out.String(), "dev-init") || !strings.Contains(out.String(), "--developer") {
		t.Fatal("missing local setup help")
	}
	for _, args := range [][]string{
		{"serve", "--developer", "--stdio", "--config", "missing", "--allow-writes=false"},
		{"serve", "--developer", "--stdio", "--config", "missing", "--capture-demo-results"},
		{"serve", "--developer", "--config", "missing"},
		{"serve", "--developer", "--stdio", "--config", "missing", "--sources", "any"},
		{"serve", "--developer", "--stdio", "--config", "missing", "--export-dir", "any"},
		{"dev-init", "--password", "SECRET"},
	} {
		if err := run(t.Context(), args, nil, &out); err == nil || err.Error() != usage || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("unexpected flag handling for %s", args[0])
		}
	}
}
