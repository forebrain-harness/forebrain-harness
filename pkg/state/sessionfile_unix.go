//go:build !windows

package state

// platformSessionFileName is the session id as it is: every character a
// session id may hold is legal in a file name here, so a session's state
// files keep the names they have always had.
func platformSessionFileName(sessionID string) string { return sessionID }
