package inboxserve

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/inbox"
	"github.com/uskanda/switchboard/internal/marker"
)

func red(name string) forge.Check {
	return forge.Check{Name: name, Done: true, Conclusion: forge.Failure}
}

// lowered is what the listing shows of the levels the gate lowered.
func (w *gateWorld) lowered(t *testing.T) []inboxapi.GateDemotion {
	t.Helper()
	st := w.list(t).GateState
	if st == nil {
		t.Fatal("the listing has no gate_state")
	}
	return st.Demoted
}

// mergedAndSettled lets the gate merge pull request 9, whose merge puts m2 on main, and see the CI of m2 pass.
func mergedAndSettled(t *testing.T, level config.Merge) *gateWorld {
	t.Helper()
	w := withMergingGate(t, level)
	w.gh.SetChecks("o", "r", "m2", green("verify"))
	w.round(t)
	if !w.merged(9) {
		t.Fatal("the pull request was not merged")
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("a merge whose base branch passed lowered the level: %+v", d)
	}
	return w
}

// revertOf is a commit as git revert writes it for the merge commit sha.
func revertOf(sha, by string) forge.Commit {
	return forge.Commit{SHA: by, Message: "Revert \"Merge pull request #9 from o/topic\"\n\nThis reverts commit " + sha + ", reversing\nchanges made to m1.\n"}
}

// What a merge of the gate put on the base branch failed its CI: the project's level goes one step down, the
// listing, the audit log and one notification say so, and the level stays lowered after a restart.
func TestAFailedBaseBranchAfterAMergeLowersTheLevel(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", red("verify"))
	w.round(t)
	if !w.merged(9) {
		t.Fatal("the pull request was not merged")
	}
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("lowered before the CI of the base branch was read: %+v", d)
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	want := inboxapi.GateDemotion{Ref: "gh:o/r", Configured: "always", Level: "auto", Cause: inboxapi.GateCauseBaseCI, Issue: "gh:o/r#50", Number: 9, At: w.now}
	if d := w.lowered(t); len(d) != 1 || d[0] != want {
		t.Fatalf("gate_state.demoted = %+v, want %+v", d, want)
	}
	ev := w.events("gate.demoted")
	if len(ev) != 1 {
		t.Fatalf("gate.demoted events = %+v", ev)
	}
	wantFields := map[string]any{"project": "gh:o/r", "from": "always", "to": "auto", "cause": "base_ci", "issue": "gh:o/r#50", "cr": 9}
	if got, _ := json.Marshal(ev[0].fields); string(got) != string(mustJSON(wantFields)) {
		t.Fatalf("gate.demoted = %s", got)
	}
	if sent := w.push.lowered(); len(sent) != 1 || sent[0].demotion != want || sent[0].from != "always" {
		t.Fatalf("notifications of a lowered level = %+v", sent)
	}
	// The same failure is not counted again.
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0] != want || len(w.events("gate.demoted")) != 1 || len(w.push.lowered()) != 1 {
		t.Fatalf("after one more listing: demoted %+v, %d events, %d notifications", d, len(w.events("gate.demoted")), len(w.push.lowered()))
	}
	// A service started again has the lowered level from the state directory.
	w.restart()
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0] != want {
		t.Fatalf("after a restart: gate_state.demoted = %+v", d)
	}
	// The next change is judged, and merged, at the lowered level.
	w.gh.SetChecks("o", "r", "m2", green("verify"))
	w.alsoDone(51, 10, "def", "m3")
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if g := w.gateOfRef(t, "gh:o/r#51"); g == nil || g.Level != "auto" || g.Verdict != inboxapi.GateMerge {
		t.Fatalf("the next change: %+v, want it merged at auto", g)
	}
	if rs := w.list(t).GateResults; len(rs) != 2 || rs[0].Level != "always" || rs[1].Level != "auto" {
		t.Fatalf("gate_results = %+v, want the first at always and the second at auto", rs)
	}
}

// A project that is auto goes to never: the gate judges and merges nothing there, and what it merged before stays
// shown as merged.
func TestAnAutoProjectIsLoweredToNeverAndTheGateMergesNothingThere(t *testing.T) {
	w := withMergingGate(t, config.MergeAuto)
	w.gh.SetChecks("o", "r", "m2", red("verify"))
	w.round(t)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	d := w.lowered(t)
	if len(d) != 1 || d[0].Configured != "auto" || d[0].Level != "never" || d[0].Cause != inboxapi.GateCauseBaseCI {
		t.Fatalf("gate_state.demoted = %+v, want auto lowered to never", d)
	}
	w.gh.SetChecks("o", "r", "m2", green("verify"))
	w.alsoDone(51, 10, "def", "m3")
	for range 2 {
		w.now = w.now.Add(11 * time.Minute)
		w.round(t)
	}
	if w.merged(10) || w.gh.Merges() != 1 {
		t.Fatalf("the gate merged in a project lowered to never: %d merges", w.gh.Merges())
	}
	if g := w.gateOfRef(t, "gh:o/r#51"); g != nil {
		t.Fatalf("an issue of a project lowered to never has a gate: %+v", g)
	}
	if g := w.gateOfRef(t, "gh:o/r#50"); g == nil || g.Verdict != inboxapi.GateMerge || g.Level != "auto" {
		t.Fatalf("what the gate merged before: %+v, want it still shown as merged at auto", g)
	}
	// It stays so after a restart.
	w.restart()
	w.now = w.now.Add(11 * time.Minute)
	w.round(t)
	if g := w.gateOfRef(t, "gh:o/r#50"); w.merged(10) || g == nil || g.Verdict != inboxapi.GateMerge {
		t.Fatalf("after a restart: merged %v, %+v", w.merged(10), g)
	}
}

// A commit that reverts a merge of the gate, put on the base branch within seven days: the level goes one step
// down, once.
func TestARevertWithinSevenDaysLowersTheLevel(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	w.now = w.now.Add(3 * 24 * time.Hour)
	w.gh.AddCommit("o", "r", "main", revertOf("m2", "r1"), w.now)
	w.round(t)
	want := inboxapi.GateDemotion{Ref: "gh:o/r", Configured: "always", Level: "auto", Cause: inboxapi.GateCauseRevert, Issue: "gh:o/r#50", Number: 9, At: w.now}
	if d := w.lowered(t); len(d) != 1 || d[0] != want {
		t.Fatalf("gate_state.demoted = %+v, want %+v", d, want)
	}
	ev := w.events("gate.demoted")
	wantFields := map[string]any{"project": "gh:o/r", "from": "always", "to": "auto", "cause": "revert", "issue": "gh:o/r#50", "cr": 9, "commit": "r1"}
	if len(ev) != 1 {
		t.Fatalf("gate.demoted events = %+v", ev)
	}
	if got, _ := json.Marshal(ev[0].fields); string(got) != string(mustJSON(wantFields)) {
		t.Fatalf("gate.demoted = %s", got)
	}
	if sent := w.push.lowered(); len(sent) != 1 || sent[0].demotion != want || sent[0].from != "always" {
		t.Fatalf("notifications of a lowered level = %+v", sent)
	}
	// The same revert, read again, and a second commit that reverts the same merge: neither lowers it further.
	w.now = w.now.Add(11 * time.Minute)
	w.gh.AddCommit("o", "r", "main", revertOf("m2", "r2"), w.now)
	w.round(t)
	w.restart()
	w.now = w.now.Add(11 * time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0] != want || len(w.events("gate.demoted")) != 1 {
		t.Fatalf("after more listings: demoted %+v, %d events", d, len(w.events("gate.demoted")))
	}
}

// The commit the gate merged is itself what a revert may name, as after a merge by fast-forward.
func TestARevertOfTheMergedCommitItselfCounts(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	w.now = w.now.Add(time.Hour)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "r1", Message: "Revert \"add a\"\n\nThis reverts commit abc.\n"}, w.now)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0].Cause != inboxapi.GateCauseRevert || d[0].Number != 9 {
		t.Fatalf("gate_state.demoted = %+v, want one for the revert of pull request 9", d)
	}
}

// On the eighth day the gate no longer follows the merge: a revert then lowers nothing.
func TestARevertAfterSevenDaysLowersNothing(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	w.now = w.now.Add(7*24*time.Hour + time.Minute)
	w.gh.AddCommit("o", "r", "main", revertOf("m2", "r1"), w.now)
	for range 2 {
		w.round(t)
		w.now = w.now.Add(11 * time.Minute)
	}
	if d := w.lowered(t); len(d) != 0 || len(w.events("gate.demoted")) != 0 {
		t.Fatalf("a revert on the eighth day lowered the level: %+v", d)
	}
}

// Commits that revert something else, take a revert back, or only speak of the merge, lower nothing.
func TestOtherCommitsOnTheBaseBranchLowerNothing(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	w.now = w.now.Add(time.Hour)
	for i, msg := range []string{
		"Revert \"something else\"\n\nThis reverts commit m1.\n",
		"Reapply \"Merge pull request #9 from o/topic\"\n\nThis reverts commit r0.\n",
		"Fix what m2 broke\n\nThe merge m2 is not reverted; abc stays.\n",
		"This reverts commit m22.\n",
		"Merge pull request #10 from o/other\n",
	} {
		w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "c" + string(rune('a'+i)), Message: msg}, w.now)
	}
	w.round(t)
	if d := w.lowered(t); len(d) != 0 || len(w.events("gate.demoted")) != 0 {
		t.Fatalf("lowered by a commit that reverts no merge of the gate: %+v", d)
	}
	if w.gh.CommitReads() == 0 {
		t.Fatal("the base branch was not read")
	}
}

// The base branch is read for reverts once every ten minutes for a project, not at every listing, and not at all
// for a project the gate merged nothing in.
func TestTheBaseBranchIsReadForRevertsEveryTenMinutes(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", green("verify"))
	w.round(t)
	if n := w.gh.CommitReads(); n != 0 {
		t.Fatalf("%d reads of the base branch before the gate merged anything", n)
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if n := w.gh.CommitReads(); n != 1 {
		t.Fatalf("%d reads of the base branch within two minutes, want 1", n)
	}
	w.now = w.now.Add(9 * time.Minute)
	w.round(t)
	if n := w.gh.CommitReads(); n != 2 {
		t.Fatalf("%d reads of the base branch after ten minutes, want 2", n)
	}
	// It is read from an hour before the merge it follows: the clock of whoever reverted may be behind.
	branch, since := w.gh.LastCommitRead()
	if merged := w.now.Add(-11 * time.Minute); branch != "o/r:main" || !since.Equal(merged.Add(-time.Hour)) {
		t.Fatalf("read %s since %s, want o/r:main since an hour before %s", branch, since, merged)
	}
}

// A base branch that cannot be read for reverts is read again after a minute, and lowers nothing meanwhile.
func TestABaseBranchThatCannotBeReadIsReadAgainSoon(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	reads := w.gh.CommitReads()
	w.now = w.now.Add(time.Hour)
	w.gh.AddCommit("o", "r", "main", revertOf("m2", "r1"), w.now)
	w.gh.FailCommits = forge.ErrNotFound
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("lowered without a read: %+v", d)
	}
	w.gh.FailCommits = nil
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || w.gh.CommitReads() != reads+2 {
		t.Fatalf("a minute later: demoted %+v after %d reads", d, w.gh.CommitReads()-reads)
	}
}

// The issue of a scheduled check that failed lowers nothing: the check fails for reasons no merge caused (Q6).
func TestAScheduledCheckThatFailsLowersNothing(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	bot := w.gh.AddUser("bot", 2)
	w.gh.AddIssue("o", "r", 60, "The check nightly failed", "The check failed.\n\n"+
		marker.Marker{Host: "here", State: marker.Checked, Check: "nightly", Reason: marker.CheckFailed}.Format(), bot)
	for range 3 {
		w.now = w.now.Add(11 * time.Minute)
		w.round(t)
	}
	if d := w.lowered(t); len(d) != 0 || len(w.events("gate.demoted")) != 0 {
		t.Fatalf("a scheduled check that failed lowered the level: %+v", d)
	}
}

// A CI that was cancelled on the base branch is no failure: it lowers nothing, as it does not make the base red.
func TestACancelledCIOnTheBaseBranchLowersNothing(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", forge.Check{Name: "verify", Done: true, Conclusion: forge.Cancelled}, green("lint"))
	w.round(t)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("a cancelled check lowered the level: %+v", d)
	}
}

// A check that failed lowers the level at once, while other checks of the commit still run; the next change waits
// until they ended.
func TestAFailedCheckLowersTheLevelWhileOthersStillRun(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", red("verify"), forge.Check{Name: "e2e"})
	w.round(t)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0].Level != "auto" {
		t.Fatalf("gate_state.demoted = %+v, want auto", d)
	}
	st, err := w.store.Read()
	if err != nil || len(st.Pending("gh:o/r")) != 1 {
		t.Fatalf("pending merges = %+v, %v; want the merge still waited on", st.Pending("gh:o/r"), err)
	}
	w.gh.SetChecks("o", "r", "m2", red("verify"), green("e2e"))
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if st, _ := w.store.Read(); len(st.Pending("gh:o/r")) != 0 || len(w.lowered(t)) != 1 {
		t.Fatalf("after the CI ended: pending %+v, demoted %+v", st.Pending("gh:o/r"), w.lowered(t))
	}
}

// The API has no way to put a lowered level back: only the host has (switchboard inbox gate restore).
func TestNoRouteRestoresALoweredLevel(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", red("verify"))
	w.round(t)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	for _, path := range []string{"/v1/gate/restore", "/v1/gate/restore/gh:o%2Fr", "/v1/gate/demoted", "/v1/gate/level"} {
		for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPut} {
			if rec := w.do(method, path, map[string]any{"project": "gh:o/r", "level": "always"}); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s = %d, want no such route", method, path, rec.Code)
			}
		}
	}
	// A stop does not put it back either.
	if code := w.stop(); code != http.StatusNoContent {
		t.Fatalf("stop = %d", code)
	}
	if d := w.lowered(t); len(d) != 1 || d[0].Level != "auto" {
		t.Fatalf("gate_state.demoted = %+v, want the level still lowered", d)
	}
}

// A level put back on the host is the configured one again from the next listing.
func TestALevelPutBackOnTheHostIsUsedAtTheNextListing(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", red("verify"))
	w.round(t)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 {
		t.Fatalf("gate_state.demoted = %+v", d)
	}
	if was, err := w.store.Restore("gh:o/r"); err != nil || was == nil {
		t.Fatalf("Restore = %+v, %v", was, err)
	}
	w.gh.SetChecks("o", "r", "m2", green("verify"))
	w.alsoDone(51, 10, "def", "m3")
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("after the restore: gate_state.demoted = %+v", d)
	}
	if g := w.gateOfRef(t, "gh:o/r#51"); g == nil || g.Level != "always" || g.Verdict != inboxapi.GateMerge {
		t.Fatalf("the next change: %+v, want it merged at always", g)
	}
	// The failure that lowered it is not counted again.
	w.now = w.now.Add(11 * time.Minute)
	w.round(t)
	if len(w.events("gate.demoted")) != 1 {
		t.Fatalf("gate.demoted events = %+v", w.events("gate.demoted"))
	}
}

// A stopped gate reads no forge, so it lowers nothing; what happened meanwhile is taken up once it is resumed.
func TestAStoppedGateLowersNothingUntilItIsResumed(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", red("verify"))
	w.round(t)
	if code := w.stop(); code != http.StatusNoContent {
		t.Fatalf("stop = %d", code)
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("lowered while stopped: %+v", d)
	}
	if _, err := w.store.Resume(); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0].Cause != inboxapi.GateCauseBaseCI {
		t.Fatalf("after the resume: gate_state.demoted = %+v", d)
	}
}

// A lowered level that does not lower the configured merge is not shown, and is in effect again once the
// configuration is wider than it: a new merge in the configuration does not take it away.
func TestAConfiguredMergeDoesNotTakeALoweredLevelAway(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", red("verify"))
	w.round(t)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	reload := func(level config.Merge) {
		cfg := *w.cfg
		cfg.Projects = append([]config.Project(nil), w.cfg.Projects...)
		cfg.Projects[0].Merge = level
		w.srv.Reload(&cfg, &inbox.Inbox{Config: &cfg, Forges: map[string]forge.Forge{forge.GitHub: w.gh, forge.GitLab: w.gl}})
	}
	reload(config.MergeAuto)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("configured auto, lowered to auto: gate_state.demoted = %+v, want none shown", d)
	}
	reload(config.MergeAlways)
	if d := w.lowered(t); len(d) != 1 || d[0].Configured != "always" || d[0].Level != "auto" {
		t.Fatalf("configured always again: gate_state.demoted = %+v", d)
	}
}
