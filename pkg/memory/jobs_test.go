package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// TestStage1SkipsBatchSessionsEvenWhenMemoryIsOn pins the generation half of
// §0.2 at the claim: a batch project's task conversation is not a stage-1
// candidate, so turning memory on cannot bill a model call for it.
func TestStage1SkipsBatchSessionsEvenWhenMemoryIsOn(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	projects := state.NewProjectStore(store.DB, store.AgentID())
	project, err := projects.Create(ctx, state.CreateProjectInput{Name: "batch", Root: t.TempDir(), ProjectType: state.ProjectTypeBatch})
	if err != nil {
		t.Fatal(err)
	}
	sessions := state.NewSessionStore(store.DB, store.AgentID())
	if err := sessions.EnsureAt(ctx, "batch-run", "batch-run", state.SessionBirth{ProjectID: project.ID, Source: state.SessionSourceConversation}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	// The process-wide default is "enabled"; the session is born disabled
	// because of the project it belongs to. Idle long enough to be a candidate,
	// and with a cwd so the SQL pre-filter cannot be what skips it.
	if _, err := store.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `UPDATE fb_sessions SET updated_at=?, created_at=?, memory_source=?, cwd=? WHERE id='batch-run'`),
		now-72*3600, now-73*3600, SessionSourceTUI, testCwd); err != nil {
		t.Fatal(err)
	}
	insertMemoryThread(t, store, "coding-thread", ThreadMemoryEnabled, SessionSourceTUI, now-72*3600)
	claims, err := store.ClaimStage1JobsForStartup(ctx, "", 10, 6, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 1 || claims[0].Thread.ThreadID != "coding-thread" {
		t.Fatalf("claims = %#v, want only the ordinary conversation", claims)
	}
}

// TestResetCancelsInFlightStageOneExtraction pins the reset boundary against an
// extraction that was already running when the reset landed (F11): clearing
// the job's ownership token is what makes the completion that arrives after
// the reset write nothing, and the job's watermark keeps the conversation
// consumed up to the reset instead of handing it back as a fresh full
// extraction.
func TestResetCancelsInFlightStageOneExtraction(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	outcome, token, err := store.TryClaimStage1Job(ctx, "thread", now-8*3600, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	if err := store.ResetScope(ctx, Scope{Kind: ScopeProject, Key: testProjectKey}); err != nil {
		t.Fatal(err)
	}
	updated, err := store.MarkStage1Succeeded(ctx, "thread", testProjectKey, token, now-8*3600, "raw", "summary", nil, 1)
	if err != nil || updated {
		t.Fatalf("an extraction in flight completed after the reset: updated=%v err=%v", updated, err)
	}
	outcome, _, err = store.TryClaimStage1Job(ctx, "thread", now-8*3600, 3600, 2)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != Stage1UpToDate {
		t.Fatalf("claim after the reset = %q, want up to date", outcome)
	}
	var payloads int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread' AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`).Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if payloads != 0 {
		t.Fatalf("the cancelled extraction wrote extracted memory after the reset: %d rows", payloads)
	}
}

// TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves pins the other half of
// that boundary: a stage-1 row names the project it belongs to, so the job that
// extracted it is closed together with the row the reset empties — even when
// the conversation's cwd no longer resolves to that project. Leaving the job
// owned would let an extraction still in flight write the forgotten memory
// back after the reset. The conversation whose stage-1 row belongs to another
// project is left alone: its cwd now resolving to the project being reset is
// not a reason to close another project's job.
func TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	// This conversation's cwd is the test project's, but its stage-1 row was
	// extracted under another project.
	insertMemoryThread(t, store, "other-project-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 8*3600, RawMemory: "raw", RolloutSummary: "summary"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "other-project-thread", ProjectKey: ProjectKey("/work/other"), SourceUpdatedAt: now - 8*3600, RawMemory: "other raw", RolloutSummary: "other summary"}); err != nil {
		t.Fatal(err)
	}
	outcome, token, err := store.TryClaimStage1Job(ctx, "thread", now-8*3600+1, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	otherOutcome, otherToken, err := store.TryClaimStage1Job(ctx, "other-project-thread", now-8*3600+1, 3600, 2)
	if err != nil || otherOutcome != Stage1Claimed {
		t.Fatalf("other project claim=%q err=%v", otherOutcome, err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET cwd='' WHERE id='thread'`); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, Scope{Kind: ScopeProject, Key: testProjectKey}); err != nil {
		t.Fatal(err)
	}
	var status, ownership string
	var leaseUntil int64
	if err := store.DB.QueryRowContext(ctx,
		`SELECT status, COALESCE(ownership_token,''), COALESCE(lease_until,0) FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindStage1, "thread", store.AgentID()).Scan(&status, &ownership, &leaseUntil); err != nil {
		t.Fatalf("the reset dropped the stage-one job row: %v", err)
	}
	if status != jobStatusDone || ownership != "" || leaseUntil != 0 {
		t.Fatalf("stage-one job after reset = status=%q ownership=%q lease_until=%d, want a closed, unowned row", status, ownership, leaseUntil)
	}
	updated, err := store.MarkStage1Succeeded(ctx, "thread", testProjectKey, token, now-8*3600+1, "raw again", "summary", nil, 2)
	if err != nil || updated {
		t.Fatalf("an extraction in flight completed after the reset: updated=%v err=%v", updated, err)
	}
	var payloads int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread' AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`).Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if payloads != 0 {
		t.Fatalf("the reset left extracted payload on the stage-one row: %d rows", payloads)
	}
	if err := store.DB.QueryRowContext(ctx,
		`SELECT status, COALESCE(ownership_token,'') FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindStage1, "other-project-thread", store.AgentID()).Scan(&status, &ownership); err != nil {
		t.Fatalf("the reset dropped another project's stage-one job row: %v", err)
	}
	if status != jobStatusRunning || ownership != otherToken {
		t.Fatalf("another project's stage-one job after the reset = status=%q ownership=%q, want the running row left alone", status, ownership)
	}
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='other-project-thread' AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`).Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if payloads != 1 {
		t.Fatalf("the reset emptied another project's stage-one payload: %d rows", payloads)
	}
}

// TestResetGlobalRecordsConsumptionEpoch pins where a global reset records when
// it happened (F11): the global scope's own job row, closed and stamped with
// the reset instant as its input watermark, so the next global pass has a
// baseline to compare the projects' surviving candidates against. Deleting the
// row instead is what let the next startup resubmit them. The instant is
// recorded in nanoseconds — the resolution the candidates' modification times
// are compared at — while the row's own finish time stays in seconds.
func TestResetGlobalRecordsConsumptionEpoch(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	claim, err := store.TryClaimGlobalPhase2(ctx, GlobalScope())
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("setup claim=%#v err=%v", claim, err)
	}
	if updated, err := store.MarkGlobalPhase2Succeeded(ctx, GlobalScope(), claim.OwnershipToken, 0, nil); err != nil || !updated {
		t.Fatalf("setup success updated=%v err=%v", updated, err)
	}
	before, beforeNanos := time.Now().Unix(), time.Now().UnixNano()
	if err := store.ResetScope(ctx, GlobalScope()); err != nil {
		t.Fatal(err)
	}
	var status string
	var inputWatermark, finishedAt, leaseUntil int64
	var ownership string
	if err := store.DB.QueryRowContext(ctx,
		`SELECT status,COALESCE(input_watermark,0),COALESCE(finished_at,0),COALESCE(lease_until,0),COALESCE(ownership_token,'')
		FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, consolidateJobKey(store.AgentID(), GlobalScope()), store.AgentID()).
		Scan(&status, &inputWatermark, &finishedAt, &leaseUntil, &ownership); err != nil {
		t.Fatalf("the global reset dropped the consolidation job row: %v", err)
	}
	now, nowNanos := time.Now().Unix(), time.Now().UnixNano()
	if status != jobStatusDone || inputWatermark < beforeNanos || inputWatermark > nowNanos {
		t.Fatalf("global job after reset = status=%q input_watermark=%d, want a done row stamped with the reset instant in nanoseconds (%d..%d)", status, inputWatermark, beforeNanos, nowNanos)
	}
	if finishedAt < before || finishedAt > now || leaseUntil != 0 || ownership != "" {
		t.Fatalf("global job after reset = finished_at=%d lease_until=%d ownership=%q, want a closed, unowned row", finishedAt, leaseUntil, ownership)
	}
}

// parameterMarks returns the parameter markers of one statement in the order
// they appear: one "?" per placeholder on SQLite and MySQL, one "$n" per
// numbered placeholder on PostgreSQL.
func parameterMarks(statement string) []string {
	var marks []string
	for i := 0; i < len(statement); i++ {
		switch {
		case statement[i] == '?':
			marks = append(marks, "?")
		case statement[i] == '$':
			j := i + 1
			for j < len(statement) && statement[j] >= '0' && statement[j] <= '9' {
				j++
			}
			if j == i+1 {
				continue
			}
			marks = append(marks, statement[i:j])
			i = j - 1
		}
	}
	return marks
}

// TestMarkGlobalPhase2FailedRecordsTheFailure pins the bookkeeping a failed
// consolidation pass leaves on its job row. The statement is assembled from a
// shared arm plus the ownership condition a call may match, and before the two
// were joined correctly every dialect failed the call with a SQL syntax error:
// the row stayed running with no last_error and no retry spent.
func TestMarkGlobalPhase2FailedRecordsTheFailure(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	claim, err := store.TryClaimGlobalPhase2(ctx, GlobalScope())
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("setup claim=%#v err=%v", claim, err)
	}
	jobKey := consolidateJobKey(store.AgentID(), GlobalScope())
	type jobRow struct {
		status, ownership, lastError string
		retryAt                      int64
		retryRemaining               int
	}
	read := func() jobRow {
		t.Helper()
		var row jobRow
		if err := store.DB.QueryRowContext(ctx,
			`SELECT status,COALESCE(ownership_token,''),COALESCE(last_error,''),COALESCE(retry_at,0),retry_remaining
			FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
			JobKindConsolidate, jobKey, store.AgentID()).Scan(&row.status, &row.ownership, &row.lastError, &row.retryAt, &row.retryRemaining); err != nil {
			t.Fatalf("read the consolidation job row: %v", err)
		}
		return row
	}
	// A failure reported under a token the row does not carry — a reset
	// re-enqueued the pass, or another pass owns it now — changes nothing.
	if updated, err := store.MarkGlobalPhase2Failed(ctx, GlobalScope(), "a-token-the-row-does-not-carry", "superseded", false); err != nil || updated {
		t.Fatalf("failure reported for a foreign token: updated=%v err=%v, want false and no error", updated, err)
	}
	if row := read(); row.status != jobStatusRunning || row.ownership != claim.OwnershipToken || row.lastError != "" || row.retryAt != 0 || row.retryRemaining != defaultRetryRemaining {
		t.Fatalf("row after a foreign token = %+v, want the running row left alone", row)
	}
	before := time.Now().Unix()
	updated, err := store.MarkGlobalPhase2Failed(ctx, GlobalScope(), claim.OwnershipToken, "model returned nothing", false)
	after := time.Now().Unix()
	if err != nil || !updated {
		t.Fatalf("failure reported for the owning token: updated=%v err=%v, want the row stamped", updated, err)
	}
	row := read()
	if row.status != jobStatusError || row.lastError != "model returned nothing" || row.retryRemaining != defaultRetryRemaining-1 {
		t.Fatalf("row after the failure = %+v, want status=%q last_error=%q retry_remaining=%d", row, jobStatusError, "model returned nothing", defaultRetryRemaining-1)
	}
	if row.retryAt < before+phase2RetryDelay || row.retryAt > after+phase2RetryDelay {
		t.Fatalf("retry_at=%d, want now+%d inside [%d,%d]", row.retryAt, phase2RetryDelay, before+phase2RetryDelay, after+phase2RetryDelay)
	}
	if row.ownership != claim.OwnershipToken {
		t.Fatalf("ownership_token=%q after the failure, want %q kept", row.ownership, claim.OwnershipToken)
	}
}

// TestMarkGlobalPhase2FailedClosesAnUnownedRow pins the allowUnowned path: a
// pass whose reset cleared the row's ownership token can still close its own
// row, while a row that carries a token still has to match — the two forms of
// the appended ownership condition are not interchangeable, and the shared arm
// must not carry one of its own.
func TestMarkGlobalPhase2FailedClosesAnUnownedRow(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	claim, err := store.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("setup claim=%#v err=%v", claim, err)
	}
	jobKey := consolidateJobKey(store.AgentID(), scope)
	read := func() (status, ownership, lastError string) {
		t.Helper()
		if err := store.DB.QueryRowContext(ctx,
			`SELECT status,COALESCE(ownership_token,''),COALESCE(last_error,'') FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
			JobKindConsolidate, jobKey, store.AgentID()).Scan(&status, &ownership, &lastError); err != nil {
			t.Fatalf("read the consolidation job row: %v", err)
		}
		return status, ownership, lastError
	}
	// allowUnowned still requires the token when the row carries one.
	if updated, err := store.MarkGlobalPhase2Failed(ctx, scope, "a-token-the-row-does-not-carry", "superseded", true); err != nil || updated {
		t.Fatalf("allowUnowned against a row owned by another token: updated=%v err=%v, want false and no error", updated, err)
	}
	// A reset that closes the row leaves no token behind; only the
	// allowUnowned form can close it.
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_memory_jobs SET ownership_token=NULL WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, jobKey, store.AgentID()); err != nil {
		t.Fatalf("clear the row's ownership token: %v", err)
	}
	if updated, err := store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, "lost ownership", false); err != nil || updated {
		t.Fatalf("strict failure on an unowned row: updated=%v err=%v, want false and no error", updated, err)
	}
	if status, _, lastError := read(); status != jobStatusRunning || lastError != "" {
		t.Fatalf("unowned row after the strict failure = status=%q last_error=%q, want it left running", status, lastError)
	}
	if updated, err := store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, "lost ownership", true); err != nil || !updated {
		t.Fatalf("allowUnowned failure on an unowned row: updated=%v err=%v, want the row stamped", updated, err)
	}
	if status, _, lastError := read(); status != jobStatusError || lastError != "lost ownership" {
		t.Fatalf("unowned row after the failure = status=%q last_error=%q, want status=%q last_error=%q", status, lastError, jobStatusError, "lost ownership")
	}
}

// TestPhase2FailArmsLeaveOwnershipToTheCaller pins the seam the failure
// statement needs on every dialect: the shared arm carries the eight parameters
// up to the status guard and the ownership condition is appended by the caller,
// so the allowUnowned form (ownership_token IS NULL) can replace it instead of
// colliding with it. SQLite and MySQL write every marker as "?", PostgreSQL
// numbers them, so the arm's last marker is $8.
func TestPhase2FailArmsLeaveOwnershipToTheCaller(t *testing.T) {
	for _, tc := range []struct {
		dialect dbx.Dialect
		last    string
	}{
		{dbx.SQLite, "?"},
		{dbx.MySQL, "?"},
		{dbx.Postgres, "$8"},
	} {
		arm := memPhase2FailSQL.For(tc.dialect)
		if strings.Contains(arm, "ownership_token") {
			t.Fatalf("%s arm carries an ownership condition of its own, which the appended one then collides with: %q", tc.dialect, arm)
		}
		marks := parameterMarks(arm)
		if len(marks) != 8 || marks[7] != tc.last {
			t.Fatalf("%s arm markers = %v, want 8 markers ending in %q", tc.dialect, marks, tc.last)
		}
	}
}

// TestPhase2FailStatementMatchesItsArguments pins the statement the caller
// assembles in every dialect: nine parameter markers — the arm's eight plus the
// appended ownership condition — with PostgreSQL numbering them $1..$9 in
// order, so the nine arguments MarkGlobalPhase2Failed passes line up one for
// one. Both ownership forms are checked, since only the appended one differs.
func TestPhase2FailStatementMatchesItsArguments(t *testing.T) {
	const argCount = 9
	numbered := []string{"$1", "$2", "$3", "$4", "$5", "$6", "$7", "$8", "$9"}
	for _, d := range []dbx.Dialect{dbx.SQLite, dbx.MySQL, dbx.Postgres} {
		token := dbx.Placeholder(d, 9)
		for _, tc := range []struct {
			allowUnowned bool
			suffix       string
		}{
			{false, ` AND ownership_token=` + token},
			{true, ` AND (ownership_token=` + token + ` OR ownership_token IS NULL)`},
		} {
			statement := memPhase2FailQuery(d, tc.allowUnowned)
			marks := parameterMarks(statement)
			if len(marks) != argCount {
				t.Fatalf("%s allowUnowned=%v: %d parameter markers, want %d: %q", d, tc.allowUnowned, len(marks), argCount, statement)
			}
			if d == dbx.Postgres {
				for i, mark := range marks {
					if mark != numbered[i] {
						t.Fatalf("postgres allowUnowned=%v: marker %d is %q, want %q: %q", tc.allowUnowned, i+1, mark, numbered[i], statement)
					}
				}
			}
			if len(statement) < len(tc.suffix) || statement[len(statement)-len(tc.suffix):] != tc.suffix {
				t.Fatalf("%s allowUnowned=%v: statement ends %q, want it to end %q", d, tc.allowUnowned, statement[len(statement)-len(tc.suffix):], tc.suffix)
			}
		}
	}
}
