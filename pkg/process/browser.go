// Starting the process's end of the browser bridge: one socket and one
// registration record per process, so the native-messaging host Chrome starts
// can dial every running harness (plan 547).
package process

import (
	"context"
	"log/slog"

	"github.com/forebrain-harness/forebrain-harness/pkg/browser"
	homepkg "github.com/forebrain-harness/forebrain-harness/pkg/home"
)

// StartBrowser runs this process's end of the browser bridge (plan 547): it
// listens on the home's run/browser endpoint and registers a record the
// native-messaging host dials. The port is installed before the listener
// answers, exactly like StartPeers: the tool table sits in the prompt prefix,
// so a call made while the service is still starting answers not-connected.
//
// It must run before the runner pool builds its first entry: a project runner
// copies the port from the base Deps when it is built (runner_pool.go), the
// same way it copies the peer port.
//
// Stopping closes the listener, drops the connections and removes the record
// and the socket, but the port stays installed — exactly as StartPeers leaves
// its own — so a call after stop answers NOT_CONNECTED through the closed
// service instead of racing a nil read from the pool's builders. The returned
// stop is safe to call more than once, and Environment.Close is the second,
// idempotent stop.
func (env *Environment) StartBrowser(ctx context.Context, surface string) (stop func()) {
	if env == nil {
		return func() {}
	}
	svc, err := browser.Start(ctx, browser.Options{Home: env.Root, Surface: surface, Version: homepkg.Version})
	if err != nil {
		slog.Warn("browser bridge not started", "err", err)
		return func() {}
	}
	env.deps().Browser = svc
	env.browser = svc
	return func() { _ = svc.Close() }
}

// closeBrowser is Environment.Close's own stop, for a surface that never ran
// its stop function (a crashed or skipped teardown).
func (env *Environment) closeBrowser() {
	if env == nil || env.browser == nil {
		return
	}
	_ = env.browser.Close()
	env.browser = nil
}
