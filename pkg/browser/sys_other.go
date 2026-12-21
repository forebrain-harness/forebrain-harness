//go:build !darwin && !linux && !windows

package browser

// procStart cannot be answered on a platform without process facilities, so no
// record there is ever judged alive and the host dials nothing.
func procStart(int) (int64, bool) { return 0, false }

// browserUserRoot is unknown on a platform with no browser table.
func browserUserRoot() (string, error) { return "", nil }

// registerNativeHost is unavailable where the installer writes no manifest.
func registerNativeHost(string, string) error { return nil }

// unregisterNativeHost is unavailable where the installer writes no manifest.
func unregisterNativeHost(string) error { return nil }

// registeredNativeHost is unavailable where the installer writes no manifest.
func registeredNativeHost(string) (string, error) { return "", nil }
