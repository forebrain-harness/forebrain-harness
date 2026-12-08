//go:build !windows

package process

// comparePathEqual compares two already-resolved paths the way this platform's
// file system does: byte for byte, because that is what a lookup here does.
func comparePathEqual(a, b string) bool { return a == b }
