package main

import (
	"strings"
	"testing"
)

func TestRealMain_Usage(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"server", "extra"}, {"agent", "extra"}, {"mcp", "extra"}} {
		var stderr strings.Builder
		if got := realMain(args, &stderr); got != 2 {
			t.Errorf("%v: exit = %d, want 2", args, got)
		}
		if !strings.Contains(stderr.String(), "usage:") || !strings.Contains(stderr.String(), "server|worker|agent|mcp") {
			t.Errorf("%v: stderr = %q", args, stderr.String())
		}
	}
}
