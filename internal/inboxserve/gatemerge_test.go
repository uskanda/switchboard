package inboxserve

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/forge/fake"
	"github.com/uskanda/switchboard/internal/gate"
	"github.com/uskanda/switchboard/internal/gatelog"
	"github.com/uskanda/switchboard/internal/gatestate"
	"github.com/uskanda/switchboard/internal/marker"
)

// withMergingGate is withGate over a project the gate merges in: gh:o/r has merge level and no merge_observe. A
// merge of pull request 9 puts the commit m2 on main.
func withMergingGate(t *testing.T, level config.Merge) *gateWorld {
	t.Helper()
	w := withGate(t, level)
	w.cfg.Projects[0].MergeObserve = false
	w.gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "main", Lands: "m2"})
	return w
}

// alsoDone adds the done issue gh:o/r#n, which meets every condition of the gate as gh:o/r#50 does: its pull request
// cr is open on main at sha, reviewed, with one ordinary file and a CI that passed. A merge of it puts lands on main.
func (w *gateWorld) alsoDone(n, cr int, sha, lands string) forge.IssueRef {
	bot := w.gh.AddUser("bot", 2)
	ref := w.gh.AddIssue("o", "r", n, "More finished work", "body", w.me)
	zero := 0
	w.gh.PostAs = "bot"
	w.gh.PostComment(ctx, ref, "### The work is done\n\n"+marker.Marker{Host: "here", Run: "d" + sha, State: marker.Done, SHA: sha, CR: cr}.Format())
	w.gh.PostComment(ctx, ref, "### Review\n\nNothing stops a merge.\n\n"+marker.Marker{Host: "here", Run: "v" + sha, State: marker.Note,
		Reason: marker.Review, SHA: sha, CR: cr, Result: marker.ResultOK, Blocking: &zero, Floor: marker.No, Critical: marker.No, Single: marker.Yes}.Format())
	w.gh.PostAs = "me"
	w.gh.AddLabel(ref, "agent:done", bot)
	w.gh.SetChange("o", "r", cr, fake.Change{Head: sha, Base: "main", Lands: lands})
	w.gh.SetChangeFiles("o", "r", cr, forge.ChangeSet{Base: "main", Head: sha, Files: []forge.ChangedFile{{Path: "src/b.go", Added: 2}}})
	w.gh.SetChecks("o", "r", sha, green("verify"))
	return ref
}

func (w *gateWorld) gateOfRef(t *testing.T, ref string) *inboxapi.Gate {
	t.Helper()
	for _, it := range w.list(t).Items {
		if it.Ref == ref {
			return it.Gate
		}
	}
	t.Fatalf("%s is not listed", ref)
	return nil
}

func (w *gateWorld) merged(cr int) bool {
	c, _ := w.gh.ChangeState("o", "r", cr)
	return c.Merged
}

func (w *gateWorld) events(name string) []auditEvent {
	var out []auditEvent
	for _, e := range w.audit.all() {
		if e.name == name {
			out = append(out, e)
		}
	}
	return out
}

func TestTheGateMergesAChangeThatMeetsEveryCondition(t *testing.T) {
	for _, level := range []config.Merge{config.MergeAlways, config.MergeAuto} {
		t.Run(string(level), func(t *testing.T) {
			w := withMergingGate(t, level)
			w.round(t)
			if !w.merged(9) {
				t.Fatal("the pull request was not merged")
			}
			g := w.gate(t)
			if g == nil || g.Level != string(level) || g.Verdict != inboxapi.GateMerge || g.Reason != "" || !g.At.Equal(w.now) {
				t.Fatalf("gate = %+v, want a merge at %s", g, w.now)
			}
			want := inboxapi.GateResult{Ref: "gh:o/r#50", Number: 9, SHA: "abc", Level: string(level), At: w.now}
			if rs := w.list(t).GateResults; len(rs) != 1 || rs[0] != want {
				t.Fatalf("gate_results = %+v, want %+v", rs, want)
			}
			// The state directory keeps the merge, with the commit it put on main.
			st, err := w.store.Read()
			if err != nil || len(st.Merges) != 1 {
				t.Fatalf("state = %+v, %v", st, err)
			}
			if m := st.Merges[0]; m.Ref != "gh:o/r#50" || m.CR != 9 || m.SHA != "abc" || m.Landed != "m2" || m.Level != string(level) || !m.At.Equal(w.now) {
				t.Fatalf("merge = %+v", m)
			}
			// The audit log names the issue, the change request, the commit and the level, and nothing else.
			ev := w.events("gate.merged")
			if len(ev) != 1 {
				t.Fatalf("gate.merged events = %+v", ev)
			}
			wantFields := map[string]any{"issue": "gh:o/r#50", "cr": 9, "sha": "abc", "level": string(level)}
			if got, _ := json.Marshal(ev[0].fields); string(got) != string(mustJSON(wantFields)) {
				t.Fatalf("gate.merged = %s", got)
			}
			if recs := w.records(t); len(recs) != 1 || recs[0].Verdict != gatelog.Merge || recs[0].SHA != "abc" {
				t.Fatalf("records = %+v", recs)
			}
			// One record on the pull request, with the gate's marker; nothing on the issue.
			c, _ := w.gh.ChangeState("o", "r", 9)
			if len(c.Notes) != 1 {
				t.Fatalf("notes on the pull request = %q", c.Notes)
			}
			if m, ok := marker.Parse(c.Notes[0]); !ok || m.State != marker.Gate || m.Reason != marker.Merged || m.SHA != "abc" || m.CR != 9 {
				t.Fatalf("the record's marker = %+v, %v\n%s", m, ok, c.Notes[0])
			}
			if !strings.Contains(c.Notes[0], "`"+string(level)+"`") {
				t.Fatalf("the record does not name the level:\n%s", c.Notes[0])
			}
			if n := len(w.gh.CommentsOf(ref50)); n != 2 {
				t.Fatalf("the issue has %d comments, want the 2 it had", n)
			}
			if ls := w.gh.Labels(ref50); len(ls) != 1 || ls[0] != "agent:done" {
				t.Fatalf("labels of the issue = %v", ls)
			}
			// One notification.
			sent := w.push.all()
			if len(sent) != 1 || sent[0].result != want || sent[0].title != "Finished work" {
				t.Fatalf("notifications = %+v", sent)
			}
		})
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// What the gate merged stays merged in the listing while the issue is listed, and is not judged or merged again,
// by the same service or by one started after it.
func TestAMergedChangeIsNotLookedAtAgain(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.round(t)
	at := w.now
	reads := w.gh.ThreadCalls()
	w.now = w.now.Add(11 * time.Minute)
	w.round(t)
	if g := w.gate(t); g.Verdict != inboxapi.GateMerge || !g.At.Equal(at) {
		t.Fatalf("after a while: %+v", g)
	}
	if n := w.gh.ThreadCalls(); n != reads {
		t.Fatalf("the gate read the thread %d more time(s)", n-reads)
	}
	// A service started again.
	w.restart()
	w.round(t)
	if g := w.gate(t); g.Verdict != inboxapi.GateMerge || !g.At.Equal(at) {
		t.Fatalf("after a restart: %+v", g)
	}
	if c, _ := w.gh.ChangeState("o", "r", 9); len(c.Notes) != 1 || w.gh.Merges() != 1 || len(w.push.all()) != 1 {
		t.Fatalf("%d note(s), %d merge(s), %d notification(s), want 1 each", len(c.Notes), w.gh.Merges(), len(w.push.all()))
	}
	// The result leaves the listing a day after the merge.
	w.now = at.Add(25 * time.Hour)
	if rs := w.list(t).GateResults; len(rs) != 0 {
		t.Fatalf("gate_results after 25 hours = %+v", rs)
	}
}

func (w *gateWorld) stop() int { return w.do(http.MethodPost, "/v1/gate/stop", nil).Code }

func TestAStoppedGateMergesNothingUntilItIsResumedOnTheHost(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	if code := w.stop(); code != http.StatusNoContent {
		t.Fatalf("stop: %d", code)
	}
	if st := w.list(t).GateState; st == nil || st.Running || st.Stopped != inboxapi.GateStoppedManual {
		t.Fatalf("gate_state = %+v, want stopped by hand", st)
	}
	w.round(t)
	if w.merged(9) {
		t.Fatal("a stopped gate merged")
	}
	if g := w.gate(t); g == nil || g.Verdict != inboxapi.GateHold || g.Reason != gate.Stopped {
		t.Fatalf("gate = %+v, want a hold for stopped", g)
	}
	if n := w.gh.ThreadCalls(); n != 0 {
		t.Fatalf("a stopped gate read %d thread(s)", n)
	}
	if ev := w.events("gate.stopped"); len(ev) != 1 {
		t.Fatalf("gate.stopped events = %+v", ev)
	}
	// A second stop is no error and changes nothing.
	if code := w.stop(); code != http.StatusNoContent {
		t.Fatalf("second stop: %d", code)
	}
	if ev := w.events("gate.stopped"); len(ev) != 1 {
		t.Fatalf("gate.stopped events after a second stop = %+v", ev)
	}
	// The API has no way back.
	for _, path := range []string{"/v1/gate/resume", "/v1/gate/start", "/v1/gate"} {
		if code := w.do(http.MethodPost, path, nil).Code; code != http.StatusNotFound {
			t.Fatalf("POST %s: %d, want 404", path, code)
		}
	}
	// A service started again is still stopped.
	w.restart()
	w.round(t)
	if st := w.list(t).GateState; w.merged(9) || st == nil || st.Stopped != inboxapi.GateStoppedManual {
		t.Fatalf("after a restart: merged %v, gate_state %+v", w.merged(9), st)
	}
	// The command line resumes it: the next listing is judged and merged.
	if was, err := w.store.Resume(); err != nil || !was {
		t.Fatalf("Resume = %v, %v", was, err)
	}
	w.round(t)
	if st := w.list(t).GateState; !w.merged(9) || st == nil || !st.Running || st.Stopped != "" {
		t.Fatalf("after the resume: merged %v, gate_state %+v", w.merged(9), st)
	}
}

// A person still merges while the gate is stopped.
func TestAPersonMergesWhileTheGateIsStopped(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.stop()
	w.round(t)
	if code, e := w.merge("gh:o/r#50", "abc"); code != http.StatusNoContent {
		t.Fatalf("merge: %d %+v", code, e)
	}
	if !w.merged(9) {
		t.Fatal("the pull request was not merged")
	}
	if st, _ := w.store.Read(); len(st.Merges) != 0 {
		t.Fatalf("a person's merge was kept as the gate's: %+v", st.Merges)
	}
}

// What the service cannot read of its own state stops the gate: it must not take a broken file for "not stopped".
func TestAStateThatCannotBeReadStopsTheGate(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	if err := os.MkdirAll(filepath.Join(w.dir.Path, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.dir.Path, gatestate.File), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.round(t)
	if w.merged(9) {
		t.Fatal("the gate merged without its state")
	}
	if st := w.list(t).GateState; st == nil || st.Running || st.Stopped != inboxapi.GateStoppedState {
		t.Fatalf("gate_state = %+v, want stopped for the state", st)
	}
	if g := w.gate(t); g == nil || g.Reason != gate.Stopped {
		t.Fatalf("gate = %+v, want a hold for stopped", g)
	}
	// A gate without a place to keep its state is the same.
	w = withMergingGate(t, config.MergeAlways)
	w.srv.Gate.State = nil
	w.round(t)
	if st := w.list(t).GateState; w.merged(9) || st == nil || st.Stopped != inboxapi.GateStoppedState {
		t.Fatalf("without a store: merged %v, gate_state %+v", w.merged(9), st)
	}
}

// Two changes of one project that are ready in the same interval: one is merged, and the other waits until the CI
// of what the merge put on the base branch has ended.
func TestTheGateMergesOneChangeOfAProjectAtATime(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.alsoDone(51, 10, "def", "m3")
	w.gh.SetChecks("o", "r", "m2", forge.Check{Name: "verify"}) // still running once it is on main
	w.round(t)
	if w.gh.Merges() != 1 {
		t.Fatalf("%d merges in one round, want 1", w.gh.Merges())
	}
	first, second := "gh:o/r#50", "gh:o/r#51"
	if !w.merged(9) {
		first, second = second, first
	}
	if g := w.gateOfRef(t, first); g.Verdict != inboxapi.GateMerge {
		t.Fatalf("%s: %+v, want merged", first, g)
	}
	if g := w.gateOfRef(t, second); g.Verdict != inboxapi.GateHold || g.Reason != gate.BasePending {
		t.Fatalf("%s: %+v, want a hold for base_pending", second, g)
	}
	// While the CI of main runs, the other waits.
	w.now = w.now.Add(30 * time.Minute)
	w.round(t)
	if w.gh.Merges() != 1 {
		t.Fatal("the gate merged while the CI of the base branch ran")
	}
	if g := w.gateOfRef(t, second); g.Reason != gate.BasePending {
		t.Fatalf("%s: %+v, want a hold for base_pending", second, g)
	}
	// It passed: the other is merged at the next listing.
	landed := "m2"
	if first == "gh:o/r#51" {
		landed = "m3"
	}
	w.gh.SetChecks("o", "r", "m2", forge.Check{Name: "verify"})
	w.gh.SetChecks("o", "r", landed, green("verify"))
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if w.gh.Merges() != 2 || !w.merged(9) || !w.merged(10) {
		t.Fatalf("%d merges, want both merged", w.gh.Merges())
	}
	if rs := w.list(t).GateResults; len(rs) != 2 {
		t.Fatalf("gate_results = %+v, want 2", rs)
	}
}

// A base branch that shows no CI for what was merged is waited on for ten minutes, and no longer.
func TestABaseBranchWithoutCIIsWaitedOnForTenMinutes(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.round(t)
	if !w.merged(9) {
		t.Fatal("the first pull request was not merged")
	}
	w.alsoDone(51, 10, "def", "m3") // m2 has no check at all
	w.now = w.now.Add(9 * time.Minute)
	w.round(t)
	if g := w.gateOfRef(t, "gh:o/r#51"); w.merged(10) || g.Reason != gate.BasePending {
		t.Fatalf("after 9 minutes: merged %v, %+v", w.merged(10), g)
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if !w.merged(10) {
		t.Fatalf("after 10 minutes: %+v", w.gateOfRef(t, "gh:o/r#51"))
	}
}

// A job that waits for a person on the base branch does not hold the next merge: the checks that run by themselves
// have ended.
func TestAManualJobOnTheBaseBranchIsNotWaitedOn(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", green("verify"), forge.Check{Name: "deploy", Done: true, Conclusion: forge.Skipped, Held: true})
	w.round(t)
	w.alsoDone(51, 10, "def", "m3")
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if !w.merged(10) {
		t.Fatalf("the second was not merged: %+v", w.gateOfRef(t, "gh:o/r#51"))
	}
}

// What the merge put on the base branch failed its CI: the wait is over, and the next change is held for the red
// base branch.
func TestAFailedBaseBranchAfterAMergeHoldsTheNextChange(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", forge.Check{Name: "verify", Done: true, Conclusion: forge.Failure})
	w.round(t)
	w.alsoDone(51, 10, "def", "m3")
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if g := w.gateOfRef(t, "gh:o/r#51"); w.merged(10) || g.Reason != gate.BaseRed {
		t.Fatalf("merged %v, %+v, want a hold for base_red", w.merged(10), g)
	}
}

func TestTheGateStopsAtTheDailyLimitOfAProject(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.srv.Gate.PerDay = 2
	for i, ago := range []time.Duration{23 * time.Hour, 2 * time.Hour} {
		m := gatestate.Merge{Ref: "gh:o/r#" + string(rune('1'+i)), CR: 100 + i, SHA: "old", Level: "always", At: w.now.Add(-ago)}
		if err := w.store.AddMerge(m); err != nil {
			t.Fatal(err)
		}
		if err := w.store.Settle(m); err != nil {
			t.Fatal(err)
		}
	}
	// Merges of another project do not count.
	if err := w.store.AddMerge(gatestate.Merge{Ref: "gh:o/s#1", CR: 1, SHA: "x", Level: "always", At: w.now}); err != nil {
		t.Fatal(err)
	}
	w.round(t)
	if g := w.gate(t); w.merged(9) || g.Verdict != inboxapi.GateHold || g.Reason != gate.DailyLimit {
		t.Fatalf("merged %v, %+v, want a hold for daily_limit", w.merged(9), g)
	}
	if recs := w.records(t); len(recs) != 1 || recs[0].Verdict != gatelog.Hold || recs[0].Reason != gate.DailyLimit {
		t.Fatalf("records = %+v", recs)
	}
	// 24 hours after the first of them, the gate merges again.
	w.now = w.now.Add(61 * time.Minute)
	w.round(t)
	if !w.merged(9) {
		t.Fatalf("after the day passed: %+v", w.gate(t))
	}
}

// A forge that refuses the merge: the reason is shown with what the forge said, and the gate looks again later, not
// at every listing.
func TestAMergeTheForgeRefusesIsShownAndTriedAgainLater(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.FailMerge = &forge.NotMergeableError{Reason: "At least 1 approving review is required by reviewers with write access."}
	w.round(t)
	g := w.gate(t)
	if w.merged(9) || g.Verdict != inboxapi.GateHold || g.Reason != gate.Refused || g.Detail != "At least 1 approving review is required by reviewers with write access." {
		t.Fatalf("merged %v, %+v, want a hold for refused with the forge's words", w.merged(9), g)
	}
	rec := w.do(http.MethodGet, "/v1/issue?ref=gh:o/r%2350", nil)
	var d inboxapi.Detail
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.Gate == nil || *d.Gate != *g {
		t.Fatalf("detail: %d gate = %+v, want %+v", rec.Code, d.Gate, g)
	}
	if ev := w.events("gate.hold"); len(ev) != 1 || ev[0].fields["reason"] != gate.Refused || ev[0].fields["detail"] != nil {
		t.Fatalf("gate.hold events = %+v, want one for refused without the forge's words", ev)
	}
	if st, _ := w.store.Read(); len(st.Merges) != 0 || len(w.push.all()) != 0 {
		t.Fatalf("a refused merge was kept or told: %+v", st.Merges)
	}
	// The next listings leave it alone.
	w.gh.FailMerge = nil
	reads := w.gh.ThreadCalls()
	w.now = w.now.Add(5 * time.Minute)
	w.round(t)
	if w.merged(9) || w.gh.ThreadCalls() != reads {
		t.Fatalf("after 5 minutes: merged %v, %d more read(s)", w.merged(9), w.gh.ThreadCalls()-reads)
	}
	// After the recheck time it is tried again.
	w.now = w.now.Add(5 * time.Minute)
	w.round(t)
	if !w.merged(9) {
		t.Fatalf("after 10 minutes: %+v", w.gate(t))
	}
}

func TestOtherRefusalsOfTheForge(t *testing.T) {
	for name, tc := range map[string]struct {
		fail error
		want string
	}{
		"the token may not merge": {forge.ErrForbidden, gate.Forbidden},
		"the head moved":          {forge.ErrHeadMoved, gate.Pushed},
	} {
		t.Run(name, func(t *testing.T) {
			w := withMergingGate(t, config.MergeAlways)
			w.gh.FailMerge = tc.fail
			w.round(t)
			if g := w.gate(t); w.merged(9) || g.Verdict != inboxapi.GateHold || g.Reason != tc.want || g.Detail != "" {
				t.Fatalf("merged %v, %+v, want a hold for %s", w.merged(9), g, tc.want)
			}
		})
	}
}

// A merge whose answer was lost: the gate asks the forge whether the change request is merged, and keeps the merge
// when it is.
func TestAMergeWhoseAnswerWasLostIsLookedUp(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.FailAfterMerge = errors.New("read: connection reset by peer")
	w.round(t)
	if g := w.gate(t); !w.merged(9) || g.Verdict != inboxapi.GateMerge {
		t.Fatalf("merged %v, %+v, want the merge kept", w.merged(9), g)
	}
	if st, _ := w.store.Read(); len(st.Merges) != 1 || st.Merges[0].Landed != "m2" {
		t.Fatalf("state = %+v", st.Merges)
	}
	if c, _ := w.gh.ChangeState("o", "r", 9); len(c.Notes) != 1 || len(w.push.all()) != 1 {
		t.Fatalf("%d note(s), %d notification(s), want 1 each", len(c.Notes), len(w.push.all()))
	}

	// A merge that failed and did not happen is no merge: the gate tries again soon.
	w = withMergingGate(t, config.MergeAlways)
	w.gh.FailMerge = errors.New("dial tcp: i/o timeout")
	w.round(t)
	if g := w.gate(t); w.merged(9) || g.Verdict != inboxapi.GateHold || g.Reason != gate.Unreadable {
		t.Fatalf("merged %v, %+v, want a hold for unreadable", w.merged(9), g)
	}
	if st, _ := w.store.Read(); len(st.Merges) != 0 {
		t.Fatalf("state = %+v, want no merge", st.Merges)
	}
	w.gh.FailMerge = nil
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if !w.merged(9) {
		t.Fatalf("a minute later: %+v", w.gate(t))
	}
}

// The record on the change request is written after the merge: a forge that refuses it leaves the merge as it is,
// and the audit log says so.
func TestARecordThatCannotBeWrittenLeavesTheMerge(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.FailNote = forge.ErrForbidden
	w.round(t)
	if g := w.gate(t); !w.merged(9) || g.Verdict != inboxapi.GateMerge {
		t.Fatalf("merged %v, %+v", w.merged(9), g)
	}
	ev := w.events("gate.comment_failed")
	if len(ev) != 1 || ev[0].fields["issue"] != "gh:o/r#50" || ev[0].fields["cr"] != 9 || ev[0].fields["sha"] != "abc" {
		t.Fatalf("gate.comment_failed events = %+v", ev)
	}
	if len(w.list(t).GateResults) != 1 || len(w.push.all()) != 1 {
		t.Fatal("the merge was not shown or told")
	}
}

// The commit a merge put on the base branch is read from the merged change request; when the forge names none, the
// head of the base branch stands in.
func TestTheCommitOnTheBaseBranchFallsBackToItsHead(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.FailMergedCommit = errors.New("503")
	w.round(t)
	if st, _ := w.store.Read(); len(st.Merges) != 1 || st.Merges[0].Landed != "m2" {
		t.Fatalf("state = %+v, want the head of main as the commit", st.Merges)
	}
}

// The gate is stopped between two listings: what it kept of a verdict to merge is not acted on.
func TestAStopTakesEffectAtTheNextListing(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "abc", forge.Check{Name: "verify"})
	w.round(t)
	if g := w.gate(t); g.Reason != gate.CIPending {
		t.Fatalf("gate = %+v", g)
	}
	w.stop()
	w.gh.SetChecks("o", "r", "abc", green("verify"))
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if g := w.gate(t); w.merged(9) || g.Reason != gate.Stopped {
		t.Fatalf("merged %v, %+v, want a hold for stopped", w.merged(9), g)
	}
}

// The forge merged, the answer was lost, and the forge could not be asked at once. The gate asks again and keeps the
// merge as its own once the forge says so, also when the merge closed the issue and took it off the listing.
func TestAMergeThatCouldNotBeLookedUpIsKeptOnceTheForgeAnswers(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.FailAfterMerge = errors.New("read: connection reset by peer")
	w.gh.FailMergedCommit = errors.New("503")
	w.round(t)
	if g := w.gate(t); !w.merged(9) || g.Verdict != inboxapi.GateHold || g.Reason != gate.Unreadable {
		t.Fatalf("merged %v, %+v, want a hold for unreadable", w.merged(9), g)
	}
	if st, _ := w.store.Read(); len(st.Merges) != 0 {
		t.Fatalf("state = %+v, want no merge yet", st.Merges)
	}
	w.gh.Close(ref50)
	w.gh.FailMergedCommit = nil
	w.now = w.now.Add(time.Minute)
	w.round(t)
	st, _ := w.store.Read()
	if len(st.Merges) != 1 || st.Merges[0].Ref != "gh:o/r#50" || st.Merges[0].CR != 9 || st.Merges[0].SHA != "abc" || st.Merges[0].Landed != "m2" {
		t.Fatalf("state = %+v, want the merge of pull request 9", st.Merges)
	}
	if c, _ := w.gh.ChangeState("o", "r", 9); len(c.Notes) != 1 || len(w.push.all()) != 1 || len(w.events("gate.merged")) != 1 {
		t.Fatalf("%d note(s), %d notification(s), %d gate.merged event(s), want 1 each", len(c.Notes), len(w.push.all()), len(w.events("gate.merged")))
	}
	// It is asked once: a later listing writes nothing more.
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if c, _ := w.gh.ChangeState("o", "r", 9); len(c.Notes) != 1 || len(w.push.all()) != 1 {
		t.Fatalf("%d note(s), %d notification(s) after another listing, want 1 each", len(c.Notes), len(w.push.all()))
	}
}

// While the gate does not know whether its merge went through, it merges nothing else in the project.
func TestAMergeNotYetLookedUpHoldsTheProject(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.FailAfterMerge = errors.New("read: connection reset by peer")
	w.gh.FailMergedCommit = errors.New("503")
	w.round(t)
	w.alsoDone(51, 10, "def", "m3")
	w.now = w.now.Add(time.Second)
	w.round(t)
	if w.merged(10) {
		t.Fatal("the gate merged another change while it did not know what became of its merge")
	}
	if g := w.gateOfRef(t, "gh:o/r#51"); g.Reason != gate.BasePending {
		t.Fatalf("gh:o/r#51: %+v, want a hold for base_pending", g)
	}
}

// A verdict to merge the gate does not act on is judged again after a while, as any verdict is: what it rests on may
// have changed on the forge without a change of the issue.
func TestAChangeTheGateWouldMergeIsJudgedAgainAfterAWhile(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Observe {
		t.Fatalf("gate = %+v, want a hold for observe", g)
	}
	// The pull request is given another base on the forge, which leaves the issue as it was.
	w.gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "release"})
	for i := 0; i < 15; i++ {
		w.now = w.now.Add(time.Minute)
		w.round(t)
	}
	if g := w.gate(t); g.Reason != gate.WrongBase {
		t.Fatalf("15 listings and minutes later: %+v, want a hold for %s", g, gate.WrongBase)
	}
}

// The merge is kept in the state directory before the gate reads anything more: a forge that does not name the commit
// on the base branch costs the gate that commit, not the merge.
func TestTheMergeIsKeptBeforeTheCommitOnTheBaseBranchIsRead(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	var kept []gatestate.Merge
	w.gh.OnMergedCommit = func() {
		st, _ := w.store.Read()
		kept = st.Merges
	}
	w.round(t)
	if len(kept) != 1 || kept[0].CR != 9 || kept[0].Landed != "" {
		t.Fatalf("state when the forge was asked for the commit = %+v, want the merge without its commit", kept)
	}
	if st, _ := w.store.Read(); len(st.Merges) != 1 || st.Merges[0].Landed != "m2" {
		t.Fatalf("state = %+v, want the commit m2 filled in", st.Merges)
	}
}

// A merge by fast-forward puts the change request's own commit on the base branch. Its checks are those the change
// request already passed, so the gate waits ten minutes for the base branch's own before it merges the next change.
func TestAFastForwardMergeIsWaitedOnForTenMinutes(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "main", Lands: "abc"})
	w.round(t)
	if !w.merged(9) {
		t.Fatalf("gate = %+v, want merged", w.gate(t))
	}
	w.alsoDone(51, 10, "def", "def")
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if g := w.gateOfRef(t, "gh:o/r#51"); w.merged(10) || g.Reason != gate.BasePending {
		t.Fatalf("a minute later: merged %v, %+v, want a hold for base_pending", w.merged(10), g)
	}
	w.now = w.now.Add(GateBaseWait)
	w.round(t)
	if !w.merged(10) {
		t.Fatalf("after GateBaseWait: %+v, want merged", w.gateOfRef(t, "gh:o/r#51"))
	}
}
