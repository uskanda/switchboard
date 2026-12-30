package inboxserve

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/forge/fake"
	"github.com/uskanda/switchboard/internal/marker"
)

// withGitLabMerge is a gate that merged merge request 3 of gl:nas/sb for the done issue gl:nas/sb#7, at always, and
// saw the CI of what the merge put on main (g2) pass.
func withGitLabMerge(t *testing.T) *gateWorld {
	t.Helper()
	w := withMergingGate(t, config.MergeNever)
	w.cfg.Forges.GitLab.AgentIdentity = "bot"
	w.cfg.TrustedAuthors.GitLab = []string{"me"}
	p := &w.cfg.Projects[1]
	p.Merge, p.BaseBranch = config.MergeAlways, "main"
	me, bot := w.gl.AddUser("me", 1), w.gl.AddUser("bot", 2)
	ref := w.gl.AddIssue("nas", "sb", 7, "Finished work", "body", me)
	zero := 0
	w.gl.PostAs = "bot"
	w.gl.PostComment(ctx, ref, "### The work is done\n\n"+marker.Marker{Host: "nas", Run: "d", State: marker.Done, SHA: "g1", CR: 3}.Format())
	w.gl.PostComment(ctx, ref, "### Review\n\nNothing stops a merge.\n\n"+marker.Marker{Host: "nas", Run: "v", State: marker.Note,
		Reason: marker.Review, SHA: "g1", CR: 3, Result: marker.ResultOK, Blocking: &zero, Floor: marker.No, Critical: marker.No, Single: marker.Yes}.Format())
	w.gl.PostAs = "me"
	w.gl.AddLabel(ref, "agent:done", bot)
	w.gl.SetChange("nas", "sb", 3, fake.Change{Head: "g1", Base: "main", Lands: "g2"})
	w.gl.SetChangeFiles("nas", "sb", 3, forge.ChangeSet{Base: "main", Head: "g1", Files: []forge.ChangedFile{{Path: "src/a.go", Added: 3}}})
	w.gl.SetChecks("nas", "sb", "g1", green("verify"))
	w.gl.SetBranchHead("nas", "sb", "main", "g0")
	w.gl.SetChecks("nas", "sb", "g0", green("verify"))
	w.gl.SetChecks("nas", "sb", "g2", green("verify"))
	w.round(t)
	if c, _ := w.gl.ChangeState("nas", "sb", 3); !c.Merged {
		t.Fatalf("the merge request was not merged: %+v", w.gateOfRef(t, "gl:nas/sb#7"))
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("a merge whose base branch passed lowered the level: %+v", d)
	}
	return w
}

// GitLab's own revert of a merge request names the merge request, not a commit (V78): it is counted in a GitLab
// project, for the merge request it names.
func TestARevertMadeWithGitLabsButtonLowersTheLevel(t *testing.T) {
	w := withGitLabMerge(t)
	w.now = w.now.Add(time.Hour)
	w.gl.AddCommit("nas", "sb", "main", forge.Commit{SHA: "x1", Message: "Revert \"Merge branch 'other' into 'main'\"\n\nThis reverts merge request !30"}, w.now)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("the revert of another merge request lowered the level: %+v", d)
	}
	w.now = w.now.Add(11 * time.Minute)
	w.gl.AddCommit("nas", "sb", "main", forge.Commit{SHA: "r1", Message: "Revert \"Merge branch 'topic' into 'main'\"\n\nThis reverts merge request !3"}, w.now)
	w.round(t)
	want := inboxapi.GateDemotion{Ref: "gl:nas/sb", Configured: "always", Level: "auto", Cause: inboxapi.GateCauseRevert, Issue: "gl:nas/sb#7", Number: 3, At: w.now}
	if d := w.lowered(t); len(d) != 1 || d[0] != want {
		t.Fatalf("gate_state.demoted = %+v, want %+v", d, want)
	}
	if ev := w.events("gate.demoted"); len(ev) != 1 || ev[0].fields["commit"] != "r1" {
		t.Fatalf("gate.demoted events = %+v, want one that names the commit r1", ev)
	}
}

// GitHub's own revert of a pull request merged with a merge commit names no commit (V78). What tells of it on the base
// branch is the merge of the branch GitHub made for it, revert-<number>-<branch>.
func TestARevertMadeWithGitHubsButtonLowersTheLevel(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	w.now = w.now.Add(time.Hour)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "x1", Message: "Merge pull request #11 from o/revert-90-topic\n\nRevert \"Other work\""}, w.now)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "x2", Message: "Revert \"Finished work\""}, w.now)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("the revert of another pull request lowered the level: %+v", d)
	}
	w.now = w.now.Add(11 * time.Minute)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "r1", Message: "Merge pull request #12 from o/revert-9-topic\n\nRevert \"Finished work\""}, w.now)
	w.round(t)
	want := inboxapi.GateDemotion{Ref: "gh:o/r", Configured: "always", Level: "auto", Cause: inboxapi.GateCauseRevert, Issue: "gh:o/r#50", Number: 9, At: w.now}
	if d := w.lowered(t); len(d) != 1 || d[0] != want {
		t.Fatalf("gate_state.demoted = %+v, want %+v", d, want)
	}
	if ev := w.events("gate.demoted"); len(ev) != 1 || ev[0].fields["commit"] != "r1" {
		t.Fatalf("gate.demoted events = %+v, want one that names the commit r1", ev)
	}
}

// Each forge's words are counted on that forge only: GitLab's name a merge request by a number that means a pull
// request of another kind elsewhere.
func TestTheWordsOfGitLabsRevertLowerNothingOnGitHub(t *testing.T) {
	w := mergedAndSettled(t, config.MergeAlways)
	w.now = w.now.Add(time.Hour)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "r1", Message: "Revert \"Merge branch 'topic' into 'main'\"\n\nThis reverts merge request !9"}, w.now)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("GitLab's words lowered the level of a GitHub project: %+v", d)
	}
}

// git revert --reference writes a shortened hash (V76): one of 7 characters or more that starts the hash of the merge
// is counted, and a shorter one is not.
func TestARevertThatNamesAShortenedHashCounts(t *testing.T) {
	const landed = "0123456789abcdef0123456789abcdef01234567"
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "main", Lands: landed})
	w.gh.SetChecks("o", "r", landed, green("verify"))
	w.round(t)
	if !w.merged(9) {
		t.Fatal("the pull request was not merged")
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	w.now = w.now.Add(time.Hour)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "x1", Message: "Take it back\n\nThis reverts commit 012345 (Finished work, 2026-11-01).\n"}, w.now)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "x2", Message: "Take it back\n\nThis reverts commit 0123456f (Other work, 2026-11-01).\n"}, w.now)
	w.round(t)
	if d := w.lowered(t); len(d) != 0 {
		t.Fatalf("a hash of 6 characters, or one of another commit, lowered the level: %+v", d)
	}
	w.now = w.now.Add(11 * time.Minute)
	w.gh.AddCommit("o", "r", "main", forge.Commit{SHA: "r1", Message: "Take it back\n\nThis reverts commit 0123456 (Finished work, 2026-11-01).\n"}, w.now)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0].Cause != inboxapi.GateCauseRevert || d[0].Number != 9 {
		t.Fatalf("gate_state.demoted = %+v, want one for the revert of pull request 9", d)
	}
}

// A level that could not be lowered in the state directory is not lost: the gate stops, the merge stays followed,
// and a service started again reads its CI anew and lowers the level then.
func TestALoweringThatCouldNotBeKeptIsMadeAfterARestart(t *testing.T) {
	w := withMergingGate(t, config.MergeAlways)
	w.gh.SetChecks("o", "r", "m2", red("verify"))
	w.round(t)
	if !w.merged(9) {
		t.Fatal("the pull request was not merged")
	}
	// The state cannot be changed when the level is to be lowered, and can be again right after: the lock is a
	// directory until the service has said that it could not lower the level.
	lock := filepath.Join(w.dir.Path, "locks", "gate.lock")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	said := false
	w.srv.Logf = func(format string, args ...any) {
		if strings.Contains(fmt.Sprintf(format, args...), "lower the level of gh:o/r") {
			once.Do(func() { said = os.Remove(lock) == nil })
		}
	}
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if !said {
		t.Fatal("the service did not say that it could not lower the level")
	}
	if st := w.list(t).GateState; st == nil || st.Stopped != inboxapi.GateStoppedState || len(st.Demoted) != 0 {
		t.Fatalf("gate_state = %+v, want a gate stopped for its state, with no level lowered yet", st)
	}
	w.restart()
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if d := w.lowered(t); len(d) != 1 || d[0].Level != "auto" || d[0].Cause != inboxapi.GateCauseBaseCI || d[0].Number != 9 {
		t.Fatalf("after a restart: gate_state.demoted = %+v, want the level lowered to auto for the failed CI", d)
	}
}
