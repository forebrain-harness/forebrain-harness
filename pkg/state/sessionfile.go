package state

import "strings"

// sessionFileStem is the file name stem a session's state files carry.
//
// An empty session id names the default session. The rest of the name is the
// platform's spelling of that id: a file name may not hold every character a
// session id may, and the platforms differ on which those are.
func sessionFileStem(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		sessionID = "default"
	}
	return platformSessionFileName(sessionID)
}
