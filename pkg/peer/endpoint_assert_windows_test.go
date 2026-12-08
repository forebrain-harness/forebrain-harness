//go:build windows

package peer

import (
	"strings"
	"testing"
)

// The endpoint assertions the Listen tests share, in the shape they take where
// an endpoint is a named pipe: there is no file to stat, so the questions are
// answered by asking whether anything answers on the name.

// assertEndpointListens proves something is listening on name.
func assertEndpointListens(t *testing.T, name string) {
	t.Helper()
	if !endpointAlive(name) {
		t.Fatalf("nothing answers on %s after listening", name)
	}
}

// endpointBaseName is the part of an endpoint name a sidecar keeps: the pipe
// name without the \\.\pipe\ prefix the namespace puts in front of it.
func endpointBaseName(name string) string { return strings.TrimPrefix(name, `\\.\pipe\`) }

// endpointContainer is what an endpoint name must not leave when a sidecar is
// chosen for it: the namespace the pipe is named in.
func endpointContainer(name string) string {
	match := pipeNamePattern.FindStringSubmatch(name)
	if match == nil {
		return ""
	}
	return `\\.\pipe\forebrain-` + match[1] + "-"
}

// leaveStaleEndpoint does nothing: a pipe leaves no file behind when its
// process is gone, so there is nothing for Listen to clear away.
func leaveStaleEndpoint(t *testing.T, name string) { t.Helper() }

// requireEndpointDirectory skips a case that is about vetting a directory,
// which only exists where endpoints are files.
func requireEndpointDirectory(t *testing.T) {
	t.Helper()
	t.Skip("endpoints are named pipes here; there is no socket directory to vet")
}
