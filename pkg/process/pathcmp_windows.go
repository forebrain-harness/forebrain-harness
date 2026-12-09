//go:build windows

package process

import "strings"

// comparePathEqual compares two already-resolved paths the way this platform's
// file system does: ignoring case, because one directory on Windows has many
// spellings and the peer guards must not read one of them as a different place.
func comparePathEqual(a, b string) bool { return strings.EqualFold(a, b) }
