//go:build !darwin && !linux && !windows

package peer

import (
	"context"
	"path/filepath"
)

// The protocol is not implemented on this platform: Enabled is false there, so
// no caller reaches these. They exist so the protocol code is the same
// everywhere.

// EndpointHasDirectory is true so a caller that does reach the file-based code
// is refused by vetSocketDir rather than handed a name nobody can serve.
//
// A caller outside this package asks through this name, so a test in another
// package can tell where an endpoint lives before it arranges for one to
// fail.
func EndpointHasDirectory() bool { return true }

// endpointHasDirectory is this package's own spelling of the same question.
func endpointHasDirectory() bool { return EndpointHasDirectory() }

func endpointNamespace() string { return "" }

func listenEndpoint(string) (endpointListener, error) { return nil, errUnsupported }

func dialEndpoint(context.Context, string) (endpointConn, error) { return nil, errUnsupported }

func endpointAlive(string) bool { return false }

func endpointIsSymlink(string) bool { return false }

func endpointInUse(error) bool { return false }

func endpointGone(error) bool { return false }

func endpointBusy(error) bool { return false }

func removeEndpoint(string) error { return errUnsupported }

func canonicalEndpoint(string) (string, bool) { return "", false }

func sidecarEndpoint(string) (string, bool) { return "", false }

func deadSidecars(string) []string { return nil }

func restrictToOwner(string) error { return nil }

// EndpointName is the socket called base in the directory namespace.
func EndpointName(namespace, base string) string { return filepath.Join(namespace, base) }
