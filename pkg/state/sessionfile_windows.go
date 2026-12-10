//go:build windows

package state

import "strings"

// platformSessionFileName spells a session id as a file name stem Windows
// accepts.
//
// A session id is not a file name: a fork worker's id joins its parts with
// colons ("agent:parent:agent:uuid"), and a channel session carries its
// channel and thread ids. Windows refuses a file name that holds a colon, so
// the characters a Windows file name may not carry are percent-encoded here,
// the way a URL carries them. The encoding is reversible and injective, so
// two session ids never share a file and the id can be recovered from the
// name.
//
// Everything else about the id is kept as it is: the names a session's state
// files have always had stay the names they have always had.
func platformSessionFileName(sessionID string) string {
	var b strings.Builder
	for _, r := range sessionID {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(windowsIllegalFileNameChars, r) {
			for _, c := range []byte(string(r)) {
				b.WriteByte('%')
				b.WriteByte(hexDigits[c>>4])
				b.WriteByte(hexDigits[c&0x0f])
			}
			continue
		}
		b.WriteRune(r)
	}
	name := b.String()
	// A name may not end in a space or a dot, and Windows reserves a few
	// device names whatever their extension is.
	name = strings.TrimRight(name, " .")
	if name == "" {
		return "_"
	}
	if isWindowsReservedName(name) {
		name = "_" + name
	}
	return name
}

// windowsIllegalFileNameChars are the characters a Windows file name may not
// hold.
const windowsIllegalFileNameChars = "<>:\"/\\|?*"

// hexDigits spell a byte in the percent-encoding.
const hexDigits = "0123456789ABCDEF"

// isWindowsReservedName reports whether name is one of the device names
// Windows reserves, whatever extension follows it.
func isWindowsReservedName(name string) bool {
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(strings.ToUpper(base), "COM") || strings.HasPrefix(strings.ToUpper(base), "LPT")) {
		c := base[3]
		return c >= '1' && c <= '9'
	}
	return false
}
