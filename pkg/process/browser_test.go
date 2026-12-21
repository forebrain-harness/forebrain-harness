package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/browser"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// browserTestHome is a forebrain home with a path short enough for the unix
// socket the bridge listens on (t.TempDir's path can exceed the 103-byte limit).
func browserTestHome(t *testing.T) string {
	t.Helper()
	base := "/private/tmp"
	if runtime.GOOS != "darwin" {
		base = os.TempDir()
	}
	home, err := os.MkdirTemp(base, "fbb")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	return home
}

// TestStartBrowserInstallsPortAndRecord pins what StartBrowser must leave
// behind: the port on Deps (like Peers), a listening endpoint, and the record
// the native-messaging host dials. Stopping closes the service and removes both
// files but keeps the port installed — a call then answers NOT_CONNECTED
// instead of racing a nil read — and stop is safe twice.
func TestStartBrowserInstallsPortAndRecord(t *testing.T) {
	home := browserTestHome(t)
	env := &Environment{Root: home}
	stop := env.StartBrowser(context.Background(), "tui")
	if env.deps().Browser == nil {
		t.Fatal("StartBrowser installed no port on Deps")
	}
	svc := env.browser
	if svc == nil {
		t.Fatal("StartBrowser recorded no service on the environment")
	}
	status := svc.Status()
	if !status.Listening || status.Endpoint == "" {
		t.Fatalf("status after StartBrowser = %+v, want listening with an endpoint", status)
	}
	records, err := browser.ReadRecords(browser.RecordsDir(home))
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	if len(records) != 1 || records[0].Surface != "tui" || records[0].PID != int64(os.Getpid()) {
		t.Fatalf("records = %+v, want one record for this process's tui bridge", records)
	}
	if records[0].Endpoint != status.Endpoint {
		t.Fatalf("record endpoint = %q, want the listening endpoint %q", records[0].Endpoint, status.Endpoint)
	}

	_, callErr := svc.Call(context.Background(), browser.Request{Tool: "snapshot"})
	var browserErr *browser.Error
	if !errors.As(callErr, &browserErr) || browserErr.Code != browser.ErrNotConnected {
		t.Fatalf("Call with no extension: err=%v, want NOT_CONNECTED", callErr)
	}

	endpoint := status.Endpoint
	recordPath := filepath.Join(browser.RecordsDir(home), fmt.Sprintf("%d.json", os.Getpid()))
	stop()
	if _, err := os.Stat(endpoint); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after stop: %v", err)
	}
	if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
		t.Fatalf("record still exists after stop: %v", err)
	}
	if env.deps().Browser == nil {
		t.Fatal("stop cleared the port: a call after stop must answer NOT_CONNECTED through the closed service")
	}
	browserErr = nil
	_, callErr = env.deps().Browser.Call(context.Background(), browser.Request{Tool: "snapshot"})
	if !errors.As(callErr, &browserErr) || browserErr.Code != browser.ErrNotConnected {
		t.Fatalf("Call after stop: err=%v, want NOT_CONNECTED", callErr)
	}
	stop() // idempotent

	env.Close()
	if env.browser != nil {
		t.Fatal("Environment.Close left the browser service installed")
	}
}

// fakeProcessBrowserBridge stands in for the bridge a process starts, so a
// test can tell the port it installed from any other.
type fakeProcessBrowserBridge struct{}

func (fakeProcessBrowserBridge) Status() browser.ServiceStatus {
	return browser.ServiceStatus{Listening: true, Endpoint: "unix:/tmp/browser-process-test.sock"}
}

func (fakeProcessBrowserBridge) Call(context.Context, browser.Request) (json.RawMessage, error) {
	return nil, &browser.Error{Code: browser.ErrNotConnected, Message: "test bridge"}
}

// TestRunnerPoolCopiesBrowserPort pins that a project runner built by the pool
// carries the process's browser bridge: the bridge is a property of this
// process, like the peer directory, so a conversation bound to a project drives
// the same extension the base runner does.
func TestRunnerPoolCopiesBrowserPort(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	env.Deps.Browser = fakeProcessBrowserBridge{}
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	project, err := projects.Create(ctx, state.CreateProjectInput{Name: "browser", Root: "/tmp/pool-browser", ProjectKey: "-tmp-pool-browser"})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	ensurePoolSessions(t, env, "sess-browser")
	if err := projects.BindSession(ctx, "sess-browser", project.ID); err != nil {
		t.Fatalf("bind session: %v", err)
	}
	runner := pool.RunnerForSession(ctx, "sess-browser")
	if runner == nil || runner == env.Runner {
		t.Fatalf("project session did not get its own runner")
	}
	if runner.Deps.Browser == nil {
		t.Fatal("the project runner dropped the process's browser port")
	}
}
