package gateway

import (
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestArtifactOpenCommandRoutesBrowserAndSystemViewer(t *testing.T) {
	if got, args := artifactOpenCommand("/tmp/page.html", "darwin", "com.google.Chrome"); got != "open" ||
		len(args) != 3 || args[0] != "-b" || args[1] != "com.google.Chrome" || args[2] != "/tmp/page.html" {
		t.Fatalf("darwin html command = %s %v", got, args)
	}
	if got, args := artifactOpenCommand("/tmp/pic.png", "darwin", ""); got != "open" || len(args) != 1 || args[0] != "/tmp/pic.png" {
		t.Fatalf("darwin image command = %s %v", got, args)
	}
	if got, args := artifactOpenCommand("/tmp/page.html", "linux", ""); got != "xdg-open" || args[0] != "/tmp/page.html" {
		t.Fatalf("linux html command = %s %v", got, args)
	}
	windowsTarget := `C:\out\report&calc%1.html`
	if got, args := artifactOpenCommand(windowsTarget, "windows", ""); got != "rundll32" || len(args) != 2 || args[0] != "url.dll,FileProtocolHandler" || args[1] != windowsTarget {
		t.Fatalf("windows html command = %s %v, want rundll32 with exact target", got, args)
	}
}

func TestHandleSessionArtifactOpenOpensRegisteredFileOnly(t *testing.T) {
	s, _ := artifactServerForTest(t)
	page := addArtifactFile(t, s.Sessions, "page.html", "<p>hi</p>\n")
	pic := addArtifactFile(t, s.Sessions, "shot.png", "\x89PNG\r\n\x1a\nbody")

	type launched struct {
		name string
		args []string
	}
	var calls []launched
	prevStart := artifactOpenStart
	prevBundle := artifactBrowserBundle
	artifactOpenStart = func(name string, args ...string) error {
		calls = append(calls, launched{name: name, args: args})
		return nil
	}
	artifactBrowserBundle = func() string { return "com.example.browser" }
	t.Cleanup(func() { artifactOpenStart = prevStart; artifactBrowserBundle = prevBundle })

	// HTML opens the browser route; PNG opens the OS viewer route.
	rec := artifactRequest(t, s, "POST", "s1", page.ID, "/open", "")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Len(t, calls, 1)
	_, wantHTMLArgs := artifactOpenCommand(page.Path, runtime.GOOS, "com.example.browser")
	require.Equal(t, wantHTMLArgs, calls[0].args)

	rec = artifactRequest(t, s, "POST", "s1", pic.ID, "/open", "")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Len(t, calls, 2)
	_, wantImgArgs := artifactOpenCommand(pic.Path, runtime.GOOS, "com.example.browser")
	require.Equal(t, wantImgArgs, calls[1].args)

	// Unknown artifact id never launches anything.
	artifactRequest(t, s, "POST", "s1", "missing-aid", "/open", "")
	require.Len(t, calls, 2)

	// A row whose bytes are gone answers 404 and never launches.
	gone := addArtifactFile(t, s.Sessions, "gone.png", "x")
	require.NoError(t, os.Remove(gone.Path))
	rec = artifactRequest(t, s, "POST", "s1", gone.ID, "/open", "")
	require.Equal(t, 404, rec.Code)
	require.Len(t, calls, 2)
}
