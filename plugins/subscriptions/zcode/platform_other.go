//go:build !darwin && !linux && !windows

// platform_other.go keeps a target this build does not ship for compiling.
//
// It is not one of the three supported systems and never runs on one of them:
// the three answer their own release in their own file, with the same
// semantics. This file exists so a build for another system does not fail on
// a missing function, and it answers "unknown" because it has nothing to
// read.
package zcode

// hostOSRelease answers the release of a system this build does not support.
func hostOSRelease() string {
	return unknownValue
}
