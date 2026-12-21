//go:build !darwin && !linux && !windows

package browser

// procStart cannot be answered on a platform without process facilities, so no
// record there is ever judged alive and the host dials nothing.
func procStart(int) (int64, bool) { return 0, false }
