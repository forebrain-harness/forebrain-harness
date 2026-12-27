//go:build !darwin

package memory

import (
	"io/fs"
	"time"
)

// osFileInfo keeps the platform helpers' signature independent of fs.FileInfo
// so neither has to import io for it.
type osFileInfo = fs.FileInfo

// MemoryFileBirthTime returns a file's creation time where the platform
// records one. Most Linux filesystems expose no birth time through stat, so
// the listing's created_at falls back to updated_at there — the sort still
// works, it just degrades to the modification order.
func MemoryFileBirthTime(info osFileInfo) (time.Time, bool) {
	return time.Time{}, false
}
