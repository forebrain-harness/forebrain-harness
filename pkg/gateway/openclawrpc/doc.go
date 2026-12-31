// Package openclawrpc implements the OpenClaw 2026.11.6 WebSocket RPC subset
// that chatibs_audit_agent's OpenclawWebsocketService requires (plan 649).
//
// File groups:
//   - codec.go: req/res/event frames, raw id echo, closed error-code set with
//     details.reason discrimination.
//   - conn.go: gorilla socket lifecycle, connect.challenge handshake, token
//     auth in connect params, SetReadLimit, protocol ping/pong, async dispatch.
//   - agent / fs / skills / agents / models / compact handlers: tenant-gated
//     mappings onto forebrain sessions, runs and primary-agent workspaces.
//
// The package never imports package gateway; gateway injects seams through
// Deps, and every cross-replica truth (run id, liveness, dedup) lives in the
// shared state database rather than process-local locks.
package openclawrpc
