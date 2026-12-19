package tui

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// /btw on the terminal reaches the engine's side-question port when no panel
// can open (plan 540): the slash context carries the session as that port, and
// the port answers from the engine's board.
func TestBtwFallsBackToTheEngineSideQuestionPort(t *testing.T) {
	ctx := context.Background()
	cs := sessionEnv{Home: t.TempDir()}.session()
	asked := 0
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(_ context.Context, sessionID, question string, _ []turn.SideExchange) (turn.SideQuestionReply, error) {
		asked++
		if sessionID != "s1" || question != "why  this?" {
			t.Fatalf("the port was asked (%q, %q)", sessionID, question)
		}
		return turn.SideQuestionReply{Answer: "a side answer"}, nil
	}}))
	slashCtx, err := cs.slashContext(ctx, "s1", "tui")
	if err != nil {
		t.Fatalf("slashContext: %v", err)
	}
	if slashCtx.SideQuestion != turn.SideQuestionHandler(cs) {
		t.Fatal("the slash context does not carry the session as its side-question port")
	}
	outcome, ok := cs.ExecuteSurfaceSlash(ctx, "s1", "/btw why  this?")
	if !ok || !outcome.Handled || outcome.Reply != "a side answer" {
		t.Fatalf("/btw = %+v, %v", outcome, ok)
	}
	if asked != 1 {
		t.Fatalf("the port was asked %d times", asked)
	}
	// No engine behind the session: the port says so.
	bare := &ChatSession{}
	if out := bare.AskSideQuestion(ctx, "s1", "why?"); out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {
		t.Fatalf("a session with no engine answered %+v", out)
	}
	if out := (*ChatSession)(nil).AskSideQuestion(ctx, "s1", "why?"); out.Response != turn.SideQuestionNoService {
		t.Fatalf("a nil session answered %+v", out)
	}
}

// The plan-540 text fallback uses the same cancellable dispatcher as /compact:
// a notification is consumed while the request is blocked, and Ctrl+C cancels
// the request rather than the conversation's main turn.
func TestBtwFallbackKeepsNotificationsResponsiveAndCancelsHandler(t *testing.T) {
	notifyCh := make(chan any, 1)
	events := make(chan inputEvent, 1)
	processed := make(chan struct{})
	cancelObserved := make(chan struct{})
	session := &fakeSession{}
	session.streamSlashFn = func(ctx context.Context, sessionID, line string) (SlashOutcome, bool) {
		if sessionID != "s1" || line != "/btw why?" {
			t.Errorf("unexpected slash call session=%q line=%q", sessionID, line)
		}
		notifyCh <- "btw-tick"
		<-ctx.Done()
		close(cancelObserved)
		return SlashOutcome{Handled: true}, true
	}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session}
	cmds := &commandController{session: session, renderer: renderer}
	done := make(chan bool, 1)
	go func() {
		dispatchActiveRunInput(context.Background(), nil, events, notifyCh,
			func(msg any) {
				if msg == "btw-tick" {
					close(processed)
				}
			}, session, renderer, nil, state, nil,
			inputEvent{kind: inputEventLine, line: "/btw why?"}, cmds,
		)
		done <- true
	}()
	select {
	case <-processed:
	case <-time.After(time.Second):
		t.Fatal("the /btw notification was not processed while its handler was blocked")
	}
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}
	select {
	case <-cancelObserved:
	case <-time.After(time.Second):
		t.Fatal("Ctrl+C did not cancel the /btw handler")
	}
	select {
	case handled := <-done:
		if !handled {
			t.Fatal("a cancelled /btw must remain handled")
		}
	case <-time.After(time.Second):
		t.Fatal("the cancelled /btw dispatcher did not return")
	}
}
