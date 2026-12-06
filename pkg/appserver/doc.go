// Package appserver runs one forebrain core server behind a stdio JSON-RPC
// channel. A surface that owns its window — the VS Code extension — spawns one
// per window: stdin carries framed requests, stdout carries framed answers,
// and the process ends with the window (stdin EOF or SIGTERM).
package appserver
