// Package testkit holds the small helpers a test needs to behave the same on
// every platform: a symlink guard for machines without the privilege, the
// Windows POSIX-shell lookup a fake executable's shim calls, and the JSON
// spelling of a path for assertions against a document.
package testkit
