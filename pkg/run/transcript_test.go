package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func TestBuildTranscriptSessionUsesTranscriptActiveView(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	require.NotNil(t, sess)
	ctx := context.Background()
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", "hello", "", state.MessagePartsJSON(llm.UserMessage(llm.Text("hello")), "hello"), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	_, err = sess.AppendStructuredMessage(ctx, "s1", "assistant", "hi", "", state.MessagePartsJSON(llm.AssistantMessage([]llm.ContentPart{llm.Text("hi")}), "hi"), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", "next", "", state.MessagePartsJSON(llm.UserMessage(llm.Text("next")), "next"), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	builder := transcriptSession{store: sess, systemPrompt: "sys", resolver: nil, projectInstructions: nil}.build
	msgs, _, err := builder(llm.WithAgentSessionID(ctx, "s1"), []llm.ContentPart{llm.Text("next")})
	require.NoError(t, err)
	require.Len(t, msgs, 4)
	require.Equal(t, llm.RoleSystem, msgs[0].Role)
	require.Equal(t, "sys", msgs[0].TextContent())
	require.Equal(t, llm.RoleUser, msgs[1].Role)
	require.Equal(t, "hello", msgs[1].TextContent())
	require.Equal(t, llm.RoleAssistant, msgs[2].Role)
	require.Equal(t, "hi", msgs[2].TextContent())
	require.Equal(t, llm.RoleUser, msgs[3].Role)
	require.Equal(t, "next", msgs[3].TextContent())
}

func TestBuildTranscriptSessionAppendsPendingUserWhenNotYetPersisted(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	require.NotNil(t, sess)
	ctx := llm.WithAgentSessionID(context.Background(), "s1")
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", "hello", "", state.MessagePartsJSON(llm.UserMessage(llm.Text("hello")), "hello"), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	builder := transcriptSession{store: sess, systemPrompt: "sys", resolver: nil, projectInstructions: nil}.build
	msgs, _, err := builder(ctx, []llm.ContentPart{llm.Text("pending")})
	require.NoError(t, err)
	require.Len(t, msgs, 3)
	require.Equal(t, "pending", msgs[2].TextContent())
}

// A resume past an approval gate carries no input of its own: every surface
// submits it with the gated run's input, which is already a row of the
// history. Appending it again put a second copy behind the parked row, where
// the orchestration had to find and drop it before the replayed result. The
// resume's projection ends with the history; an ordinary turn with the same
// input still gets it appended.
func TestBuildTranscriptSessionResumeCarriesNoInput(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	ctx := llm.WithAgentSessionID(context.Background(), "s1")
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))
	parked := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-gate", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: "{}"}})
	require.NoError(t, sess.AppendMessageSequence(ctx, "s1", []llm.Message{llm.UserMessage(llm.Text("implement the plan")), parked}, "gpt-main", ""))

	builder := transcriptSession{store: sess, systemPrompt: "sys"}.build
	input := []llm.ContentPart{llm.Text("implement the plan")}
	resumeCtx := tool.WithToolApprovalResume(ctx, &tool.ToolApprovalResumeState{Session: []llm.Message{llm.SystemMessage("sys"), llm.UserMessage(llm.Text("implement the plan")), parked}})
	msgs, idx, err := builder(resumeCtx, input)
	require.NoError(t, err)
	require.Len(t, msgs, 3, "system, the stored input, the parked row: %v", roles(msgs))
	require.True(t, sameHistoryMessage(msgs[2], parked), "the resume's projection must end with the parked row: %v", roles(msgs))
	require.Equal(t, 3, idx)

	// The control, on a settled conversation: an ordinary turn with the same
	// input still gets it appended.
	require.NoError(t, sess.Ensure(ctx, "s2", "s2"))
	require.NoError(t, sess.AppendMessageSequence(ctx, "s2", []llm.Message{
		llm.UserMessage(llm.Text("implement the plan")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("done")}),
	}, "gpt-main", ""))
	plain, _, err := builder(llm.WithAgentSessionID(context.Background(), "s2"), input)
	require.NoError(t, err)
	require.Len(t, plain, 4, "an ordinary turn still appends its input: %v", roles(plain))
	require.Equal(t, "implement the plan", plain[3].TextContent())
}

// When the repair that heals a transcript cannot be written, the read must
// neither fail the turn nor send the dangling row as it is: every strict
// endpoint refuses a tool_use its next message does not answer (MiniMax: "tool
// call result does not follow tool call (2013)"). The read falls back to a
// placeholder for each unanswered call, in this request alone, and the store
// keeps the row. A read-only connection is the cheapest way to make the repair
// fail while the read still succeeds.
func TestHistoryPlacesAPlaceholderWhenTheRepairCannotBeWritten(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := state.Open(ctx, path, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	writer := state.NewSessionStore(db, "main")
	parked := llm.AssistantMessage(nil,
		llm.ToolCall{ID: "call-gate", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "gated", Arguments: "{}"}})
	rows := []llm.Message{llm.UserMessage(llm.Text("implement the plan")), parked, llm.UserMessage(llm.Text("and then some"))}
	for _, sid := range []string{"s-readonly", "s-owned"} {
		require.NoError(t, writer.Ensure(ctx, sid, sid))
		require.NoError(t, writer.AppendMessageSequence(ctx, sid, rows, "gpt-main", ""))
	}

	ro, err := state.OpenReadOnly(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ro.Close() })
	reader := transcriptSession{store: state.NewSessionStore(ro, "main"), systemPrompt: "sys"}
	history, err := reader.history(ctx, "s-readonly")
	require.NoError(t, err)
	require.Len(t, history, 4, "user, parked, placeholder, user: %v", roles(history))
	require.Equal(t, llm.RoleTool, history[2].Role)
	require.Equal(t, "call-gate", history[2].ToolCallID)
	require.Equal(t, historyPendingResult, history[2].TextContent())
	// The store kept its row: the next repair still has the dangling call to settle.
	stored, err := writer.ListTranscriptMessages(ctx, "s-readonly", 50)
	require.NoError(t, err)
	require.Len(t, stored, 3, "the fallback writes nothing: %v", roles(stored))

	// The control: through a connection that can write, the repair settles the
	// call no result answers, and it is not sent at all.
	history, err = transcriptSession{store: writer, systemPrompt: "sys"}.history(ctx, "s-owned")
	require.NoError(t, err)
	require.Len(t, history, 2, "user, user: %v", roles(history))
	for _, msg := range history {
		require.Equal(t, llm.RoleUser, msg.Role, "the repaired read carries no tool row: %v", roles(history))
	}
}

func TestBuildTranscriptSessionIncludesSystemAddendum(t *testing.T) {
	builder := transcriptSession{store: nil, systemPrompt: "sys", resolver: nil, projectInstructions: nil}.build
	ctx := tool.WithSystemAddendum(context.Background(), "<project_context>\nproject_root: /repo/demo\n</project_context>")

	msgs, _, err := builder(ctx, []llm.ContentPart{llm.Text("pwd")})
	require.NoError(t, err)
	require.Len(t, msgs, 3)
	require.Equal(t, llm.RoleSystem, msgs[0].Role)
	require.Equal(t, "sys", msgs[0].TextContent())
	require.Equal(t, "pwd", msgs[1].TextContent())
	require.True(t, msgs[2].IsMeta)
	require.Contains(t, msgs[2].TextContent(), "project_root: /repo/demo")
}

func TestBuildTranscriptSessionInjectsExplicitSkillBeforeUser(t *testing.T) {
	builder := transcriptSession{store: nil, systemPrompt: "sys", resolver: nil, projectInstructions: nil}.build
	ctx := WithExplicitSkillActivation(context.Background(), "review", "<skill>\n<name>review</name>\nReview carefully.\n</skill>")

	msgs, _, err := builder(ctx, []llm.ContentPart{llm.Text("check this diff")})
	require.NoError(t, err)
	require.Len(t, msgs, 3)
	require.Equal(t, llm.RoleSystem, msgs[0].Role)
	require.True(t, msgs[1].IsMeta)
	require.Contains(t, msgs[1].TextContent(), "selected the `review` skill")
	require.Contains(t, msgs[1].TextContent(), "Review carefully.")
	require.Equal(t, llm.RoleUser, msgs[2].Role)
	require.False(t, msgs[2].IsMeta)
	require.Equal(t, "check this diff", msgs[2].TextContent())
}

// TestExplicitSkillActivationSurvivesFailedRetryWithoutDuplication is a
// regression test for a bug where an explicit-skill slash command (e.g.
// `/context-restore`) that failed on its first attempt (transient provider
// error) and was retried by the user produced a jumbled, duplicated
// transcript: the activation block, the user's turn, and the environment
// context were interleaved out of order with an extra copy of the user turn.
// The root cause was persisting the per-request activation message (which is
// rebuilt from context on every call) to the transcript, which misaligned
// AppendMessageSequence's prefix comparison against the pre-pipeline user row
// and caused the whole turn to be re-appended on the next attempt.
func TestExplicitSkillActivationSurvivesFailedRetryWithoutDuplication(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")

	ctx := llm.WithAgentSessionID(context.Background(), "s1")
	ctx = tool.WithSystemAddendum(ctx, "<project_context>\nproject_root: /repo\n</project_context>")
	ctx = WithExplicitSkillActivation(ctx, "context-restore", "<skill_instructions>restore</skill_instructions>")
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))

	turnText := "I ran /context-restore with no additional arguments. Carry out the activated skill's instructions for this session now."
	parts := []llm.ContentPart{llm.Text(turnText)}

	// Turn 1: dispatchUserTurnContent's pre-pipeline write persists the raw
	// user turn before the LLM call is made.
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", "/context-restore", "", state.MessagePartsJSON(llm.UserMessage(parts...), turnText), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	builder := transcriptSession{store: sess, systemPrompt: "sys", resolver: nil, projectInstructions: nil}.build
	firstAttempt, _, err := builder(ctx, parts)
	require.NoError(t, err)

	// Turn 1's LLM call fails (e.g. a transient 503). The failure path
	// persists the partial capture, which is the constructed state.
	require.NoError(t, sess.AppendMessageSequence(ctx, "s1", firstAttempt, "", ""))

	// Turn 2: the user retries the same slash command. Another pre-pipeline
	// write persists another raw user turn.
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", "/context-restore", "", state.MessagePartsJSON(llm.UserMessage(parts...), turnText), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	secondAttempt, _, err := builder(ctx, parts)
	require.NoError(t, err)

	// Exactly one ephemeral activation block, injected fresh for this call and
	// never duplicated from a persisted copy.
	activationCount := 0
	userCount := 0
	for _, m := range secondAttempt {
		text := m.TextContent()
		if strings.Contains(text, "skill for this request") {
			activationCount++
			require.True(t, m.Ephemeral, "activation block must be ephemeral")
		}
		if strings.Contains(text, "ran /context-restore") {
			userCount++
		}
	}
	require.Equal(t, 1, activationCount, "activation block must not be duplicated")
	// Two real user sends occurred (turn 1 failed, turn 2 retried), so two
	// occurrences is correct history - not the three the original bug produced
	// for these same two sends.
	require.Equal(t, 2, userCount, "two real sends must yield exactly two user turns, not three")
}

func TestBuildTranscriptSessionOnlyAppendsChangedEnvironment(t *testing.T) {
	addendum := "<project_context>\nproject_root: /repo/demo\n</project_context>"
	existing := promptCacheEnvironmentMessage(addendum, false)
	if _, changed := changedPromptCacheEnvironment([]llm.Message{existing}, addendum); changed {
		t.Fatal("unchanged environment must not be resent")
	}
	updated, changed := changedPromptCacheEnvironment([]llm.Message{existing}, addendum+"\ncurrent_working_directory: /repo/demo/sub")
	require.True(t, changed)
	require.True(t, updated.IsMeta)
	require.Contains(t, updated.TextContent(), "current_working_directory")
}

func TestBuildTranscriptSessionKeepsPriorRequestAsExactPrefix(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	ctx := llm.WithAgentSessionID(context.Background(), "cache-prefix")
	ctx = tool.WithSystemAddendum(ctx, "<project_context>stable</project_context>")
	require.NoError(t, sess.Ensure(ctx, "cache-prefix", "cache-prefix"))

	firstUser := llm.UserMessage(llm.Text("first"))
	require.NoError(t, sess.AppendMessageSequence(ctx, "cache-prefix", []llm.Message{firstUser}, "", ""))
	builder := transcriptSession{store: sess, systemPrompt: "stable system", resolver: nil, projectInstructions: nil}.build
	first, _, err := builder(ctx, firstUser.Parts)
	require.NoError(t, err)
	require.Len(t, first, 3)

	firstCompleted := append(append([]llm.Message(nil), first...), llm.AssistantMessage([]llm.ContentPart{llm.Text("done")}))
	require.NoError(t, sess.AppendMessageSequence(ctx, "cache-prefix", firstCompleted, "", ""))
	secondUser := llm.UserMessage(llm.Text("second"))
	require.NoError(t, sess.AppendMessageSequence(ctx, "cache-prefix", []llm.Message{
		firstUser,
		first[2],
		firstCompleted[3],
		secondUser,
	}, "", ""))

	second, _, err := builder(ctx, secondUser.Parts)
	require.NoError(t, err)
	require.Greater(t, len(second), len(first))
	require.Equal(t, first, second[:len(first)], "the previous request must remain an exact prefix")
	require.Equal(t, 1, countPromptCacheEnvironmentMessages(second), "unchanged environment must not be resent")
}

func countPromptCacheEnvironmentMessages(messages []llm.Message) int {
	count := 0
	for _, msg := range messages {
		if msg.IsMeta && strings.HasPrefix(msg.TextContent(), promptCacheEnvironmentPrefix) {
			count++
		}
	}
	return count
}

// TestBuildTranscriptSessionReplacesRawImageUserWithEnriched is a regression
// test for a duplicate-user-message bug on image-attachment turns.
//
// dispatchUserTurnContent persists a raw user message (text + file_reference)
// before the run. The pipeline then hands the runner enriched parts containing
// the text and base64 image. The builder loads the transcript (which already
// contains the raw user) and must replace it with the enriched version, not
// append a second user message.
func TestBuildTranscriptSessionReplacesRawImageUserWithEnriched(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	require.NotNil(t, sess)
	ctx := llm.WithAgentSessionID(context.Background(), "s1")
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))

	// Real tiny PNG so rehydrate can read + encode it from the file_reference.
	img := filepath.Join(t.TempDir(), "clip.png")
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(img, png, 0o600))

	userText := "explain this image"
	// Persist the raw user turn exactly as buildSurfaceUserPartsJSON does for
	// images: text + file_reference (no "[attachment parsed]" marker).
	rawParts := state.MessagePartsJSON(llm.UserMessage(llm.Text(userText)), userText)
	rawParts = state.AppendRawPartJSON(rawParts, state.FileReferencePartJSON(img, "clip.png", "image/png"))
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", userText, "", rawParts, "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	// Enriched parts the pipeline hands to the runner keep the user text intact
	// and carry the image as the live turn sends it: the picture, then the
	// line naming its file — the same line the replay writes, which is what
	// keeps the stored turn recognisable as this one.
	image, err := turn.AttachmentImageParts(img, userText)
	require.NoError(t, err)
	enriched := append([]llm.ContentPart{llm.Text(userText)}, image...)

	builder := transcriptSession{store: sess, systemPrompt: "sys", resolver: PathResolver{}, projectInstructions: nil}.build
	msgs, _, err := builder(ctx, enriched)
	require.NoError(t, err)

	// system + single user (enriched, replacing the raw one) = 2 messages.
	require.Len(t, msgs, 2)
	require.Equal(t, llm.RoleSystem, msgs[0].Role)
	require.Equal(t, llm.RoleUser, msgs[1].Role)
	require.Equal(t, userText+"\n"+llm.ImageSourceNote(img), msgs[1].TextContent())

	userCount := 0
	for _, m := range msgs {
		if m.Role == llm.RoleUser {
			userCount++
		}
	}
	require.Equal(t, 1, userCount, "duplicate user message sent to LLM")
}

// A process serves both surfaces from one Runner, and they record file
// references in different namespaces: the web surface an upload ID, a terminal
// attachment an absolute path. Resolving only one namespace let every replayed
// terminal image fall back to its text placeholder, so the model never saw the
// picture the user had attached.
func TestChainResolverCoversBothFileIDNamespaces(t *testing.T) {
	// An absolute path is platform-shaped; "/srv" is not absolute on Windows,
	// where the path namespace is a drive path.
	uploadPath := filepath.Join(t.TempDir(), "upload-1.png")
	attachmentPath := filepath.Join(t.TempDir(), "shot.png")
	uploads := FilertResolver{Resolve: func(_ context.Context, fileID string) (string, bool) {
		if fileID == "upload-1" {
			return uploadPath, true
		}
		return "", false
	}}
	resolver := ChainResolver{uploads, PathResolver{}}

	if got, ok := resolver.ResolveFilePath(context.Background(), "upload-1"); !ok || got != uploadPath {
		t.Fatalf("upload id resolved to %q ok=%v", got, ok)
	}
	if got, ok := resolver.ResolveFilePath(context.Background(), attachmentPath); !ok || got != attachmentPath {
		t.Fatalf("attachment path resolved to %q ok=%v", got, ok)
	}
	if _, ok := resolver.ResolveFilePath(context.Background(), "not-an-id-or-path"); ok {
		t.Fatal("an id in neither namespace must not resolve")
	}
	if _, ok := (ChainResolver{nil}).ResolveFilePath(context.Background(), "/abs"); ok {
		t.Fatal("a nil member must be skipped, not resolve")
	}
}

// The first resolver that answers wins, so an upload ID is never re-read as a
// path and a path is never looked up as an upload.
func TestChainResolverTakesTheFirstResolverThatAnswers(t *testing.T) {
	first := FilertResolver{Resolve: func(context.Context, string) (string, bool) { return "/first", true }}
	second := FilertResolver{Resolve: func(context.Context, string) (string, bool) { return "/second", true }}
	if got, _ := (ChainResolver{first, second}).ResolveFilePath(context.Background(), "x"); got != "/first" {
		t.Fatalf("chain resolved to %q, want /first", got)
	}
}

// TestUserInputPartsRehydratesFileReferenceToImage pins the @/upload replay
// channel: a user row stored with a file_reference for an image is handed to
// the model as a real image part, not the bare name text placeholder. This
// channel already worked — the test keeps it from regressing.
func TestUserInputPartsRehydratesFileReferenceToImage(t *testing.T) {
	img := filepath.Join(t.TempDir(), "clip.png")
	raw, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(img, raw, 0o600))

	userText := "explain this image"
	partsJSON := state.MessagePartsJSON(llm.UserMessage(llm.Text(userText)), userText)
	partsJSON = state.AppendRawPartJSON(partsJSON, state.FileReferencePartJSON(img, "clip.png", "image/png"))

	sent := UserInputParts(context.Background(), PathResolver{}, partsJSON, llm.NativeMediaKinds{})
	images := 0
	for _, part := range sent {
		if part.Type == llm.ContentTypeImageBase64 {
			images++
			if part.MIMEType != "image/png" {
				t.Fatalf("image mime = %q want image/png", part.MIMEType)
			}
		}
	}
	require.Equal(t, 1, images)
	require.NotEmpty(t, sent)
	require.Equal(t, userText, sent[0].Text)
}

// noisePNG returns an incompressible w×h PNG: random pixels keep the encoded
// size at essentially the raw size, so a test can put an image over the
// default 3 MiB part budget without committing a binary fixture. A fixed seed
// keeps it deterministic.
func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(rng.Intn(256)), G: uint8(rng.Intn(256)), B: uint8(rng.Intn(256)), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode noise png: %v", err)
	}
	return buf.Bytes()
}

// TestToolImageRowPersistsAsReferenceAndRehydratesIdentically pins 057's core
// invariant end to end through the production seams: a tool result's image
// part knows the file it was built from, so the transcript stores a
// file_reference (no base64 in the row), and a reload re-derives — through the
// same ImagePartWithin ladder, from the same file — a part byte-identical to
// the one the live turn sent. That identity is what keeps a resumed request's
// prefix the one the provider already cached.
func TestToolImageRowPersistsAsReferenceAndRehydratesIdentically(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	ctx := context.Background()
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))

	// The file every production path (read_file, PDF page, MCP block) has on
	// disk before the part is built. Over the default budget so the ladder
	// downscales it: the live part is a re-encoding, not the raw bytes.
	imgPath := filepath.Join(t.TempDir(), "shot.png")
	raw := noisePNG(t, 1024, 1024)
	require.NoError(t, os.WriteFile(imgPath, raw, 0o600))
	live, res, err := llm.ImagePartWithin(imgPath, "image/png", raw, 0)
	require.NoError(t, err)
	require.True(t, res.Scaled, "the test image must exercise the downscale ladder")
	require.Equal(t, imgPath, live.SourcePath)

	// Persist exactly as message_sync does for a tool result.
	toolMsg := llm.ToolResultMessage("call-1", llm.Text("saved"), live)
	require.NoError(t, sess.AppendMessageSequence(ctx, "s1", []llm.Message{toolMsg}, "", ""))

	// (a) The stored row carries a file_reference, never the base64.
	rows, err := sess.ListAllMessages(ctx, "s1", 0)
	require.NoError(t, err)
	stored := ""
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(row.Role), llm.RoleTool) {
			stored = row.PartsJSON
		}
	}
	require.NotEmpty(t, stored, "tool row not persisted")
	require.NotContains(t, stored, "base64")
	require.Contains(t, stored, "file_reference")
	require.Contains(t, stored, testkit.JSONPath(t, imgPath))

	// (b) Reload + rehydrate reproduces the live part field for field,
	// base64 string and MIME included.
	entries, err := sess.ListTranscriptMessagesWithRefs(ctx, "s1", 100)
	require.NoError(t, err)
	msgs := rehydrateImageReferences(ctx, PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	var rehydrated *llm.Message
	for i := range msgs {
		if msgs[i].Role == llm.RoleTool {
			rehydrated = &msgs[i]
		}
	}
	require.NotNil(t, rehydrated, "tool message missing after reload")
	require.Equal(t, "call-1", rehydrated.ToolCallID)
	require.Equal(t, []llm.ContentPart{llm.Text("saved"), live}, rehydrated.Parts)

	// (c) With the file gone, rehydration is best-effort: nothing errors, and
	// the model still learns which attachment it is missing and why. The note
	// is the same sentence a live turn writes (llm.UnsendableImageNote), so a
	// conversation that hit this reads the same however it was sent.
	require.NoError(t, os.Remove(imgPath))
	entries, err = sess.ListTranscriptMessagesWithRefs(ctx, "s1", 100)
	require.NoError(t, err)
	msgs = rehydrateImageReferences(ctx, PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	for i := range msgs {
		if msgs[i].Role != llm.RoleTool {
			continue
		}
		require.Len(t, msgs[i].Parts, 2)
		require.True(t,
			strings.HasPrefix(msgs[i].Parts[1].Text, "[attachment] shot.png (image/png) — not sent: "),
			"degraded part = %q", msgs[i].Parts[1].Text)
	}
}

// solidPNG returns an incompressible-free w×h PNG of one colour: small on
// disk, arbitrary in pixels — the shape of a screenshot that is far under the
// byte budget and still past the provider's per-side ceiling.
func solidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 210, G: 220, B: 230, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// TestToolImageRowRehydratesWithinProviderSideLimit pins that a tool row's
// re-derivation obeys the provider's per-side ceiling. A 2640x11576 screenshot
// is under the byte budget and was sent verbatim before this fix, so every
// later request of the session answered 400; the ladder now shrinks it, and
// the reload produces exactly what the live turn sent.
func TestToolImageRowRehydratesWithinProviderSideLimit(t *testing.T) {
	t.Setenv(llm.ImageMaxBytesEnv, "")
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	ctx := context.Background()
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))

	imgPath := filepath.Join(t.TempDir(), "shot.png")
	raw := solidPNG(t, 100, 9000)
	require.Less(t, len(raw), llm.DefaultMaxImageBytes, "the test image must be under the byte budget")
	require.NoError(t, os.WriteFile(imgPath, raw, 0o600))

	live, res, err := llm.ImagePartWithin(imgPath, "image/png", raw, 0)
	require.NoError(t, err)
	require.True(t, res.Scaled, "a 9000px side must go through the ladder")
	require.LessOrEqual(t, res.Height, llm.MaxImageSidePixels)

	require.NoError(t, sess.AppendMessageSequence(ctx, "s1", []llm.Message{
		llm.ToolResultMessage("call-1", llm.Text("saved"), live),
	}, "", ""))

	entries, err := sess.ListTranscriptMessagesWithRefs(ctx, "s1", 100)
	require.NoError(t, err)
	msgs := rehydrateImageReferences(ctx, PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	var rehydrated *llm.Message
	for i := range msgs {
		if msgs[i].Role == llm.RoleTool {
			rehydrated = &msgs[i]
		}
	}
	require.NotNil(t, rehydrated, "tool message missing after reload")
	require.Len(t, rehydrated.Parts, 2)
	require.Equal(t, live, rehydrated.Parts[1], "replay must re-derive the part the live turn sent")

	decoded, err := base64.StdEncoding.DecodeString(rehydrated.Parts[1].ImageBase64)
	require.NoError(t, err)
	w, h := llm.DecodeImageConfig(decoded)
	require.LessOrEqual(t, w, llm.MaxImageSidePixels, "replayed image is %dpx wide", w)
	require.LessOrEqual(t, h, llm.MaxImageSidePixels, "replayed image is %dpx tall", h)
}

// TestSurfaceTurnContentPartsNoteMatchesPersistedReference pins the live/replay
// identity of the degraded sentence: what the terminal's live turn puts in the
// request is byte-for-byte what the stored row replays as. A note that differed
// per path would fork the cached prefix at the message it was written, which is
// exactly what this feature is meant to end.
func TestSurfaceTurnContentPartsNoteMatchesPersistedReference(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "fake.png")
	require.NoError(t, os.WriteFile(bad, []byte("not an image"), 0o600))
	attachments := []turn.InputAttachment{{Path: bad, Label: "fake.png"}}

	parts, _, _, warnings, err := turn.SurfaceTurnContentParts("look", "look", attachments, llm.NativeMediaKinds{})
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	var live string
	for _, part := range parts {
		if part.Type == llm.ContentTypeText && strings.HasPrefix(part.Text, "[attachment]") {
			live = part.Text
		}
	}
	require.NotEmpty(t, live, "the live turn wrote no note: %+v", parts)

	partsJSON := turn.BuildSurfaceUserPartsJSON("look", attachments)
	replayed := UserInputParts(context.Background(), PathResolver{}, partsJSON, llm.NativeMediaKinds{})
	var note string
	for _, part := range replayed {
		if part.Type == llm.ContentTypeText && strings.HasPrefix(part.Text, "[attachment]") {
			note = part.Text
		}
	}
	require.Equal(t, live, note, "live and replay disagree about why the image is missing")
	require.Equal(t, warnings[0], note)
}

// TestUserImageAttachmentRehydratesIdenticallyToLiveImageFile pins the user
// half of the budget contract end to end: an over-budget attachment the live
// turn sent through llm.ImageFile rehydrates from its file_reference through
// the same function, and the deterministic ladder makes the reload
// byte-identical to the first send — so a resumed request's prefix stays the
// one the provider already cached.
func TestUserImageAttachmentRehydratesIdenticallyToLiveImageFile(t *testing.T) {
	t.Setenv(llm.ImageMaxBytesEnv, "") // the default budget, not a stray env value
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	ctx := context.Background()
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))

	// Over the default budget so ImageFile downscales: the live part is a
	// re-encoding, not the raw bytes.
	imgPath := filepath.Join(t.TempDir(), "shot.png")
	raw := noisePNG(t, 1024, 1024)
	require.NoError(t, os.WriteFile(imgPath, raw, 0o600))
	live, err := llm.ImageFile(imgPath)
	require.NoError(t, err)
	sent, err := base64.StdEncoding.DecodeString(live.ImageBase64)
	require.NoError(t, err)
	if len(sent) >= len(raw) {
		t.Fatalf("the test image must exercise the downscale ladder: sent %d of %d bytes", len(sent), len(raw))
	}

	// Persist exactly as BuildSurfaceUserPartsJSON does for a user turn:
	// text + file_reference by path, never the base64.
	userText := "explain this image"
	rawParts := state.MessagePartsJSON(llm.UserMessage(llm.Text(userText)), userText)
	rawParts = state.AppendRawPartJSON(rawParts, state.FileReferencePartJSON(imgPath, "shot.png", "image/png"))
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", userText, "", rawParts, "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	// Reload + rehydrate reproduces the live part field for field.
	entries, err := sess.ListTranscriptMessagesWithRefs(ctx, "s1", 100)
	require.NoError(t, err)
	msgs := rehydrateImageReferences(ctx, PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	var rehydrated *llm.Message
	for i := range msgs {
		if msgs[i].Role == llm.RoleUser {
			rehydrated = &msgs[i]
		}
	}
	require.NotNil(t, rehydrated, "user message missing after reload")
	require.Equal(t, []llm.ContentPart{llm.Text(userText), live, llm.Text(llm.ImageSourceNote(imgPath))}, rehydrated.Parts)
	// And it is exactly what the live terminal turn sends for that attachment.
	liveTurn, err := turn.AttachmentImageParts(imgPath, userText)
	require.NoError(t, err)
	require.Equal(t, liveTurn, rehydrated.Parts[1:])

	// A message whose own text names the file is not told where it is again:
	// live and replay both stop after the image, field for field.
	namedText := "as the screenshot in " + imgPath + " shows, the row is off by one"
	namedParts := state.MessagePartsJSON(llm.UserMessage(llm.Text(namedText)), namedText)
	namedParts = state.AppendRawPartJSON(namedParts, state.FileReferencePartJSON(imgPath, "shot.png", "image/png"))
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", namedText, "", namedParts, "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	entries, err = sess.ListTranscriptMessagesWithRefs(ctx, "s1", 100)
	require.NoError(t, err)
	msgs = rehydrateImageReferences(ctx, PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	rehydrated = nil
	for i := range msgs {
		if msgs[i].Role == llm.RoleUser {
			rehydrated = &msgs[i]
		}
	}
	require.NotNil(t, rehydrated, "the naming user message is missing after reload")
	namedLive, err := turn.AttachmentImageParts(imgPath, namedText)
	require.NoError(t, err)
	require.Len(t, namedLive, 1, "the text names the file: the live turn must not repeat it")
	require.Equal(t, []llm.ContentPart{llm.Text(namedText), namedLive[0]}, rehydrated.Parts)
}

// TestReviewRowReplaysWithoutASecondMention pins what the plan reviewer's own
// turn replays as — the row every later review request is prefixed with. The
// worker stores the task as parts[0] (the prompt, whose <images> block names
// every picture's file), then the label and the file_reference of each image,
// and never the source line. Replaying that row must send the picture once and
// name its file only in the text: a second mention would put the same path in
// the same message twice, and a live/replay difference at this row would fork
// the prefix the provider cached.
func TestReviewRowReplaysWithoutASecondMention(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	ctx := context.Background()
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))

	img := filepath.Join(t.TempDir(), "clip.png")
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(img, png, 0o600))

	label := "Image 1 of message 1:"
	prompt := "Review the plan below.\n\n<images>\nEach line names one of the images the request attached and the file it is stored in.\n" +
		label + " " + img + "\n</images>"
	partsJSON := state.MessagePartsJSON(llm.UserMessage(llm.Text(prompt), llm.Text(label)), prompt)
	partsJSON = state.AppendRawPartJSON(partsJSON, state.FileReferencePartJSON(img, "clip.png", "image/png"))
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", prompt, "", partsJSON, "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	entries, err := sess.ListTranscriptMessagesWithRefs(ctx, "s1", 100)
	require.NoError(t, err)
	msgs := rehydrateImageReferences(ctx, PathResolver{}, entries, llm.NativeMediaKinds{}, nil)
	require.Len(t, msgs, 1)
	got := msgs[0].Parts
	require.Len(t, got, 3, "parts = %#v", got)
	require.Equal(t, prompt, got[0].Text)
	require.Equal(t, label, got[1].Text)
	require.Equal(t, llm.ContentTypeImageBase64, got[2].Type)
	notes := 0
	for _, part := range got {
		if llm.IsImageSourceNote(part) {
			notes++
		}
	}
	require.Zero(t, notes, "the row's own text already names the file: %#v", got)
	require.Equal(t, 1, strings.Count(got[0].Text, img), "the path is named once, in the text")
}

// A terminal image picked with @ was stored by bare path with no type. Such a
// reference is still the image its bytes name: replay must send the picture,
// not the "[attachment] name" placeholder, or the model loses the image the
// user attached from the second request on — and a message whose image was
// refused on a text-only model never shows it at all.
func TestHistoryRehydratesAnUntypedImageReference(t *testing.T) {
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	ctx := llm.WithAgentSessionID(context.Background(), "s1")
	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))

	img := filepath.Join(t.TempDir(), "clip.png")
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(img, png, 0o600))

	text := "what is this\n[Image #1]"
	parts := state.MessagePartsJSON(llm.UserMessage(llm.Text(text)), text)
	parts = state.AppendRawPartJSON(parts, state.FileReferencePartJSON(img, "clip.png", ""))
	_, err = sess.AppendStructuredMessage(ctx, "s1", "user", text, "", parts, "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	history, err := transcriptSession{store: sess, systemPrompt: "sys", resolver: PathResolver{}}.history(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, history, 1)
	var images int
	for _, part := range history[0].Parts {
		require.NotEqual(t, "[attachment] clip.png", strings.TrimSpace(part.Text), "the image was replayed as its name")
		if part.Type == llm.ContentTypeImageBase64 {
			require.Equal(t, "image/png", part.MIMEType)
			images++
		}
	}
	require.Equal(t, 1, images)
}

// The composition root loads the Runner first and wires its FileResolver
// afterwards (process.Environment.wireRunner). A history that captured the
// resolver at Load therefore had none for the life of the process, and every
// stored image replayed to the model as its name: the picture a message
// attached reached the model once, live, and was gone from the next request
// on — and a message whose image was refused on a text-only model never
// showed it at all, even after /model switched to one that can see.
func TestHistoryUsesTheFileResolverWiredAfterLoad(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	const sid = "cli-image-replay"
	require.NoError(t, sessions.Ensure(ctx, sid, sid))

	img := filepath.Join(t.TempDir(), "clip.png")
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(img, png, 0o600))
	text := "what is this\n[Image #1]"
	parts := state.MessagePartsJSON(llm.UserMessage(llm.Text(text)), text)
	parts = state.AppendRawPartJSON(parts, state.FileReferencePartJSON(img, "clip.png", "image/png"))
	_, err = sessions.AppendStructuredMessage(ctx, sid, "user", text, "", parts, "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	model := &recordingTextLLM{}
	restore := SetLLMOverrideForTest(model)
	defer restore()
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg)}
	require.NoError(t, r.Load())
	r.FileResolver = PathResolver{}

	_, err = RunText(r, llm.WithAgentSessionID(ctx, sid), "continue")
	require.NoError(t, err)
	require.NotEmpty(t, model.requests)
	images := 0
	for _, msg := range model.requests[0] {
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeImageBase64 {
				images++
			}
		}
	}
	require.Equal(t, 1, images, "the stored image must replay as pixels, not its name")
}

// writePDFAttachment writes a tiny file whose leading bytes are a PDF header.
func writePDFAttachment(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "demo.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n"), 0o600); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	return path
}

// A PDF the conversation's model takes is replayed as a file part, from the same
// file_reference the row has always stored.
func TestUserInputPartsRehydratesNativeMedia(t *testing.T) {
	pdf := writePDFAttachment(t)
	userText := "summarise this"
	partsJSON := state.MessagePartsJSON(llm.UserMessage(llm.Text(userText)), userText)
	partsJSON = state.AppendRawPartJSON(partsJSON, state.FileReferencePartJSON(pdf, "demo.pdf", "application/pdf"))

	sent := UserInputParts(context.Background(), PathResolver{}, partsJSON, llm.NativeMediaKinds{PDF: true})
	require.Len(t, sent, 2)
	require.Equal(t, userText, sent[0].Text)
	require.Equal(t, llm.ContentTypeFileBase64, sent[1].Type)
	require.Equal(t, "application/pdf", sent[1].MIMEType)
	require.Equal(t, "demo.pdf", sent[1].FileName)
}

// The same row, on a model that does not take a PDF — the switch off, or a
// /model switch to a model without the capability — keeps the placeholder it has
// always replayed as, byte for byte.
func TestUserInputPartsKeepsThePlaceholderWithoutTheCapability(t *testing.T) {
	pdf := writePDFAttachment(t)
	userText := "summarise this"
	partsJSON := state.MessagePartsJSON(llm.UserMessage(llm.Text(userText)), userText)
	partsJSON = state.AppendRawPartJSON(partsJSON, state.FileReferencePartJSON(pdf, "demo.pdf", "application/pdf"))

	sent := UserInputParts(context.Background(), PathResolver{}, partsJSON, llm.NativeMediaKinds{})
	require.Len(t, sent, 2)
	require.Equal(t, llm.ContentTypeText, sent[1].Type)
	require.Equal(t, "[attachment] demo.pdf (application/pdf)", sent[1].Text)
}

// A reference stored before its type was kept still names its kind from the
// file's own bytes, so an old PDF row is sent natively too.
func TestUserInputPartsSniffsTheKindWhenTheRowStoredNoType(t *testing.T) {
	pdf := writePDFAttachment(t)
	userText := "summarise this"
	partsJSON := state.MessagePartsJSON(llm.UserMessage(llm.Text(userText)), userText)
	partsJSON = state.AppendRawPartJSON(partsJSON, state.FileReferencePartJSON(pdf, "demo.pdf", ""))

	sent := UserInputParts(context.Background(), PathResolver{}, partsJSON, llm.NativeMediaKinds{PDF: true})
	require.Len(t, sent, 2)
	require.Equal(t, llm.ContentTypeFileBase64, sent[1].Type)
}

// A file that is gone degrades to the note the image path writes for the same
// accident, rather than keeping a placeholder that claims the model was handed
// bytes it never saw.
func TestUserInputPartsDegradesAFileThatNoLongerExists(t *testing.T) {
	pdf := filepath.Join(t.TempDir(), "gone.pdf")
	userText := "summarise this"
	partsJSON := state.MessagePartsJSON(llm.UserMessage(llm.Text(userText)), userText)
	partsJSON = state.AppendRawPartJSON(partsJSON, state.FileReferencePartJSON(pdf, "gone.pdf", "application/pdf"))

	sent := UserInputParts(context.Background(), PathResolver{}, partsJSON, llm.NativeMediaKinds{PDF: true})
	require.Len(t, sent, 2)
	require.Equal(t, llm.ContentTypeText, sent[1].Type)
	require.True(t, strings.HasPrefix(sent[1].Text, "[attachment] gone.pdf (application/pdf) — not sent: "),
		"degraded text = %q", sent[1].Text)
}

// A meta user row persisted before the turn (a peer delivery note, a process
// exit note) must be recognised by transcript reconciliation: the enriched copy
// the run carries keeps the stored row's meta identity, so the same message is
// not appended a second time as a plain user row — which would also drop the
// note's origin from the last user row.
func TestBuildTranscriptSessionKeepsStoredUserMetaIdentity(t *testing.T) {
	ctx := llm.WithAgentSessionID(context.Background(), "s-meta")
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	require.NoError(t, sess.Ensure(ctx, "s-meta", "s-meta"))

	const note = "Peer message delivery update: held by the receiving session"
	row := llm.UserMessage(llm.Text(note))
	row.IsMeta = true
	row.Origin = state.MessageOriginPeerStatus
	_, err = turn.PersistUserTurn(ctx, sess, turn.UserTurn{
		SessionID:  "s-meta",
		ModelInput: note,
		Parts:      []llm.ContentPart{llm.Text(note)},
		PartsJSON:  state.MessagePartsJSON(row, note),
	})
	require.NoError(t, err)

	builder := transcriptSession{store: sess, systemPrompt: "sys"}.build
	msgs, _, err := builder(ctx, []llm.ContentPart{llm.Text(note)})
	require.NoError(t, err)
	require.Equal(t, llm.RoleUser, msgs[len(msgs)-1].Role)
	require.True(t, msgs[len(msgs)-1].IsMeta, "the enriched copy keeps the stored row's meta identity")

	// Reconcile the run's message list the way transcriptProgress.flush does:
	// the message already stored must not be written again.
	require.NoError(t, sess.AppendMessageSequenceForRun(ctx, "s-meta", "run-1", msgs, "", ""))
	var rows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM fb_messages WHERE session_id=? AND role='user'`, "s-meta").Scan(&rows))
	require.Equal(t, 1, rows, "the meta user message must be persisted once")
	var partsJSON string
	require.NoError(t, db.QueryRow(`SELECT parts FROM fb_messages WHERE session_id=? AND role='user' ORDER BY id DESC LIMIT 1`, "s-meta").Scan(&partsJSON))
	require.Equal(t, state.MessageOriginPeerStatus, state.MessageOrigin(partsJSON))
}

func TestExtraSystemPromptTransientBuildInjection(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "extra-sys.db"))
	require.NoError(t, err)
	defer db.Close()

	ss := state.NewSessionStore(db, "main")
	require.NoError(t, ss.Ensure(ctx, "s-extra", "s-extra"))
	_, err = ss.Append(ctx, "s-extra", llm.RoleUser, "previous question")
	require.NoError(t, err)

	ts := transcriptSession{store: ss, systemPrompt: "base system prompt"}
	parts := []llm.ContentPart{llm.Text("current question")}

	baseMsgs, baseN, err := ts.build(ctx, parts)
	require.NoError(t, err)
	noKeyMsgs, noKeyN, err := ts.build(context.Background(), parts)
	require.NoError(t, err)
	require.Equal(t, baseMsgs, noKeyMsgs, "no-key build must equal baseline verbatim")
	require.Equal(t, baseN, noKeyN)

	rowsBefore, err := ss.ListRecentMessages(ctx, "s-extra", 50)
	require.NoError(t, err)

	ctx1 := WithExtraSystemPrompt(ctx, "ROUND_INSTRUCTION_ONE")
	m1, n1, err := ts.build(ctx1, parts)
	require.NoError(t, err)
	require.NotEmpty(t, m1)
	require.Equal(t, llm.RoleSystem, m1[0].Role)
	require.Contains(t, m1[0].TextContent(), "ROUND_INSTRUCTION_ONE")
	require.Len(t, m1, len(baseMsgs)+1)
	require.Equal(t, baseN+1, n1)

	// Transcript rows did not change (nothing persisted).
	rowsAfter, err := ss.ListRecentMessages(ctx, "s-extra", 50)
	require.NoError(t, err)
	require.Len(t, rowsAfter, len(rowsBefore))

	// Next request overrides, never accumulates.
	ctx2 := WithExtraSystemPrompt(ctx, "ROUND_INSTRUCTION_TWO")
	m2, _, err := ts.build(ctx2, parts)
	require.NoError(t, err)
	require.Contains(t, m2[0].TextContent(), "ROUND_INSTRUCTION_TWO")
	extraCount := 0
	for _, m := range m2 {
		if strings.Contains(m.TextContent(), "ROUND_INSTRUCTION_TWO") {
			extraCount++
		}
		require.NotContains(t, m.TextContent(), "ROUND_INSTRUCTION_ONE")
	}
	require.Equal(t, 1, extraCount)

	// Rebuild with the same ctx (retry path) produces an identical slice (no duplicate append).
	m1Again, _, err := ts.build(ctx1, parts)
	require.NoError(t, err)
	require.Equal(t, m1, m1Again)
}
