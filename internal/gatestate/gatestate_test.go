package gatestate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/state"
)

var t0 = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)

func open(t *testing.T, d state.Dir, now *time.Time) *Store {
	t.Helper()
	s := Open(d)
	s.Now = func() time.Time { return *now }
	return s
}

func read(t *testing.T, s *Store) State {
	t.Helper()
	st, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAStateDirectoryWithoutTheFileIsAGateThatRuns(t *testing.T) {
	now := t0
	st := read(t, open(t, state.Dir{Path: t.TempDir()}, &now))
	if st.Stopped != nil || len(st.Merges) != 0 {
		t.Fatalf("state = %+v, want an empty one", st)
	}
}

// The stop is kept in the file, so that it holds after the service starts again, and whoever opens the directory
// sees it: the service and the command line are two processes.
func TestAStopSurvivesAReopenAndAResumeEndsIt(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	now := t0
	s := open(t, d, &now)
	if ran, err := s.Stop(); err != nil || !ran {
		t.Fatalf("Stop = %v, %v, want it to stop a gate that ran", ran, err)
	}
	if _, err := os.Stat(filepath.Join(d.Path, "inbox", "gate.json")); err != nil {
		t.Fatalf("the state is not in inbox/gate.json: %v", err)
	}
	again := open(t, d, &now)
	if st := read(t, again); st.Stopped == nil || !st.Stopped.At.Equal(t0) {
		t.Fatalf("after a reopen: %+v, want stopped at %s", st.Stopped, t0)
	}
	// A second stop keeps the time of the first.
	now = t0.Add(time.Hour)
	if ran, err := again.Stop(); err != nil || ran {
		t.Fatalf("a second Stop = %v, %v", ran, err)
	}
	if st := read(t, again); st.Stopped == nil || !st.Stopped.At.Equal(t0) {
		t.Fatalf("after a second stop: %+v, want stopped at %s", st.Stopped, t0)
	}
	was, err := again.Resume()
	if err != nil || !was {
		t.Fatalf("Resume = %v, %v, want it to end a stop", was, err)
	}
	if st := read(t, s); st.Stopped != nil {
		t.Fatalf("after the resume: %+v", st.Stopped)
	}
	if was, err := again.Resume(); err != nil || was {
		t.Fatalf("a resume of a gate that runs = %v, %v", was, err)
	}
}

func TestMergesAreCountedByProjectWithinADay(t *testing.T) {
	now := t0
	s := open(t, state.Dir{Path: t.TempDir()}, &now)
	add := func(ref string, at time.Time) {
		t.Helper()
		if err := s.AddMerge(Merge{Ref: ref, CR: 9, SHA: "abc", Landed: "m2", Level: "auto", At: at}); err != nil {
			t.Fatal(err)
		}
	}
	add("gh:o/r#50", t0.Add(-25*time.Hour))
	add("gh:o/r#51", t0.Add(-23*time.Hour))
	add("gh:o/r#52", t0.Add(-time.Hour))
	add("gh:o/other#3", t0.Add(-time.Hour))
	add("gl:g/sub/p#7", t0.Add(-time.Hour))
	st := read(t, s)
	if n := st.MergedSince("gh:o/r", t0.Add(-24*time.Hour)); n != 2 {
		t.Fatalf("merges of gh:o/r within a day = %d, want 2", n)
	}
	if n := st.MergedSince("gl:g/sub/p", t0.Add(-24*time.Hour)); n != 1 {
		t.Fatalf("merges of gl:g/sub/p within a day = %d, want 1", n)
	}
	if n := st.MergedSince("gh:o", t0.Add(-24*time.Hour)); n != 0 {
		t.Fatalf("merges of gh:o = %d: a project is not a prefix of another", n)
	}
}

// A merge is waited for until the CI of what it put on the base branch has ended: Settle marks that.
func TestAMergeIsPendingUntilItIsSettled(t *testing.T) {
	now := t0
	s := open(t, state.Dir{Path: t.TempDir()}, &now)
	m := Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Landed: "m2", Level: "always", At: t0}
	if err := s.AddMerge(m); err != nil {
		t.Fatal(err)
	}
	p := read(t, s).Pending("gh:o/r")
	if len(p) != 1 || p[0].Ref != "gh:o/r#50" || p[0].Landed != "m2" {
		t.Fatalf("pending = %+v", p)
	}
	if got := read(t, s).Pending("gh:o/other"); len(got) != 0 {
		t.Fatalf("pending of another project = %+v", got)
	}
	now = t0.Add(5 * time.Minute)
	if err := s.Settle(m); err != nil {
		t.Fatal(err)
	}
	st := read(t, s)
	if p := st.Pending("gh:o/r"); len(p) != 0 {
		t.Fatalf("pending after Settle = %+v", p)
	}
	if len(st.Merges) != 1 || !st.Merges[0].Settled.Equal(now) {
		t.Fatalf("merges = %+v, want the one settled at %s", st.Merges, now)
	}
}

func TestMergesAreKeptForSevenDays(t *testing.T) {
	now := t0
	s := open(t, state.Dir{Path: t.TempDir()}, &now)
	if err := s.AddMerge(Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Level: "auto", At: t0.Add(-8 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMerge(Merge{Ref: "gh:o/r#51", CR: 10, SHA: "def", Level: "auto", At: t0.Add(-6 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	st := read(t, s)
	if len(st.Merges) != 1 || st.Merges[0].Ref != "gh:o/r#51" {
		t.Fatalf("merges = %+v, want only the one of the last seven days", st.Merges)
	}
}

// A file that is not what the gate wrote is no state: the gate must not take it for "not stopped".
func TestAFileThatIsNoStateIsAnError(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(d.Path, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Path, File), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := t0
	s := open(t, d, &now)
	if _, err := s.Read(); err == nil {
		t.Fatal("Read of a broken file gave no error")
	}
	if err := s.AddMerge(Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Level: "auto", At: t0}); err == nil {
		t.Fatal("AddMerge over a broken file gave no error")
	}
	// A stop is taken even then: it only narrows.
	if _, err := s.Stop(); err != nil {
		t.Fatalf("Stop over a broken file: %v", err)
	}
	if st := read(t, s); st.Stopped == nil {
		t.Fatal("the stop was not kept")
	}
}

// The service and the command line change the file from two processes: a change made between a read and a write of
// the other is not lost.
func TestTwoStoresDoNotLoseEachOthersChanges(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	now := t0
	service, cli := open(t, d, &now), open(t, d, &now)
	if err := service.AddMerge(Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Level: "auto", At: t0}); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := service.AddMerge(Merge{Ref: "gh:o/r#51", CR: 10, SHA: "def", Level: "auto", At: t0}); err != nil {
		t.Fatal(err)
	}
	st := read(t, cli)
	if st.Stopped == nil || len(st.Merges) != 2 {
		t.Fatalf("state = %+v, want the stop and both merges", st)
	}
}

func TestProjectOf(t *testing.T) {
	for ref, want := range map[string]string{"gh:o/r#50": "gh:o/r", "gl:g/sub/p#7": "gl:g/sub/p", "gh:o/r": "gh:o/r"} {
		if got := ProjectOf(ref); got != want {
			t.Errorf("ProjectOf(%q) = %q, want %q", ref, got, want)
		}
	}
}

// A merge leaves what is read seven days after it was made, also when nothing rewrote the file since: a merge the
// gate still waits on does not hold its project for longer.
func TestAMergeOlderThanSevenDaysIsNotReadEvenBeforeTheFileIsRewritten(t *testing.T) {
	now := t0
	s := open(t, state.Dir{Path: t.TempDir()}, &now)
	if err := s.AddMerge(Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Landed: "m1", Level: "auto", At: t0}); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(7*24*time.Hour - time.Minute)
	if st := read(t, s); len(st.Pending("gh:o/r")) != 1 {
		t.Fatalf("pending = %+v, want the merge still waited on", st.Pending("gh:o/r"))
	}
	now = t0.Add(7*24*time.Hour + time.Minute)
	if st := read(t, s); len(st.Merges) != 0 || len(st.Pending("gh:o/r")) != 0 {
		t.Fatalf("merges = %+v, want none after seven days", st.Merges)
	}
}

func demote(t *testing.T, s *Store, m Merge, configured config.Merge, cause, by string) *Demotion {
	t.Helper()
	d, err := s.Demote(m, configured, cause, by)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A merge whose base branch failed its CI, or that was reverted, lowers the level of its project by one step:
// always to auto, auto to never. The lowered level is kept in the file, so that it holds after a restart.
func TestAMergeThatWentWrongLowersTheLevelOfItsProjectByOneStep(t *testing.T) {
	now := t0
	d := state.Dir{Path: t.TempDir()}
	s := open(t, d, &now)
	first := Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Landed: "m2", Base: "main", Level: "always", At: t0}
	second := Merge{Ref: "gh:o/r#51", CR: 10, SHA: "def", Landed: "m3", Base: "main", Level: "auto", At: t0.Add(time.Hour)}
	other := Merge{Ref: "gh:o/s#7", CR: 8, SHA: "fff", Landed: "m9", Base: "main", Level: "always", At: t0}
	for _, m := range []Merge{first, second, other} {
		if err := s.AddMerge(m); err != nil {
			t.Fatal(err)
		}
	}
	now = t0.Add(2 * time.Hour)
	got := demote(t, s, first, config.MergeAlways, CauseBaseCI, "")
	want := Demotion{Level: "auto", From: "always", Cause: CauseBaseCI, Ref: "gh:o/r#50", CR: 9, At: now}
	if got == nil || *got != want {
		t.Fatalf("the first demotion = %+v, want %+v", got, want)
	}
	// A new store, as a service started again has, reads the lowered level; the other project is as configured.
	st := read(t, open(t, d, &now))
	if l := st.LevelOf("gh:o/r", config.MergeAlways); l != config.MergeAuto {
		t.Fatalf("level of gh:o/r = %q, want auto", l)
	}
	if l := st.LevelOf("gh:o/s", config.MergeAlways); l != config.MergeAlways {
		t.Fatalf("level of gh:o/s = %q, want always", l)
	}
	if !st.Merges[0].Failed {
		t.Fatalf("the merge does not say its base branch failed: %+v", st.Merges[0])
	}
	// The second merge was reverted: one more step, from the level in effect.
	now = t0.Add(3 * time.Hour)
	got = demote(t, s, second, config.MergeAlways, CauseRevert, "r1")
	want = Demotion{Level: "never", From: "auto", Cause: CauseRevert, Ref: "gh:o/r#51", CR: 10, At: now}
	if got == nil || *got != want {
		t.Fatalf("the second demotion = %+v, want %+v", got, want)
	}
	st = read(t, s)
	if l := st.LevelOf("gh:o/r", config.MergeAlways); l != config.MergeNever {
		t.Fatalf("level of gh:o/r = %q, want never", l)
	}
	if st.Merges[1].Reverted != "r1" {
		t.Fatalf("the merge does not name the commit that reverted it: %+v", st.Merges[1])
	}
	// Nothing is below never: the cause is kept on the merge, and the level stays.
	if got := demote(t, s, first, config.MergeAlways, CauseRevert, "r2"); got != nil {
		t.Fatalf("a demotion below never = %+v", got)
	}
	if d, ok := read(t, s).Demoted["gh:o/r"]; !ok || d != want {
		t.Fatalf("demoted = %+v, want the second demotion kept", read(t, s).Demoted)
	}
}

// One cause of one merge lowers the level once, however often the gate comes upon it.
func TestACauseOfAMergeIsCountedOnce(t *testing.T) {
	now := t0
	s := open(t, state.Dir{Path: t.TempDir()}, &now)
	m := Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Landed: "m2", Base: "main", Level: "always", At: t0}
	if err := s.AddMerge(m); err != nil {
		t.Fatal(err)
	}
	if got := demote(t, s, m, config.MergeAlways, CauseBaseCI, ""); got == nil || got.Level != "auto" {
		t.Fatalf("the first time = %+v", got)
	}
	if got := demote(t, s, m, config.MergeAlways, CauseBaseCI, ""); got != nil {
		t.Fatalf("the failed base branch was counted again: %+v", got)
	}
	if got := demote(t, s, m, config.MergeAlways, CauseRevert, "r1"); got == nil || got.Level != "never" {
		t.Fatalf("the revert of the same merge = %+v, want one more step", got)
	}
	if got := demote(t, s, m, config.MergeAlways, CauseRevert, "r2"); got != nil {
		t.Fatalf("a second revert of the same merge was counted: %+v", got)
	}
}

// The gate goes by the stricter of the configured merge and the lowered level; a new merge in the configuration
// does not take the lowered level away.
func TestTheStricterOfTheConfiguredAndTheLoweredLevelIsUsed(t *testing.T) {
	st := State{Demoted: map[string]Demotion{"gh:o/r": {Level: "auto", From: "always"}}}
	for configured, want := range map[config.Merge]config.Merge{
		config.MergeAlways: config.MergeAuto,
		config.MergeAuto:   config.MergeAuto,
		config.MergeNever:  config.MergeNever,
		"":                 config.MergeNever,
	} {
		if got := st.LevelOf("gh:o/r", configured); got != want {
			t.Errorf("configured %q, lowered to auto: level %q, want %q", configured, got, want)
		}
	}
	st.Demoted["gh:o/r"] = Demotion{Level: "never", From: "auto"}
	if got := st.LevelOf("gh:o/r", config.MergeAlways); got != config.MergeNever {
		t.Errorf("lowered to never: level %q", got)
	}
	// A level in the file that is none of the three lets nothing through.
	st.Demoted["gh:o/r"] = Demotion{Level: "everything"}
	if got := st.LevelOf("gh:o/r", config.MergeAlways); got != config.MergeNever {
		t.Errorf("an unknown lowered level: level %q, want never", got)
	}
}

// A project is lowered from the level in effect: one that is auto by its configuration goes to never.
func TestADemotionStartsFromTheLevelInEffect(t *testing.T) {
	now := t0
	s := open(t, state.Dir{Path: t.TempDir()}, &now)
	m := Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Landed: "m2", Base: "main", Level: "auto", At: t0}
	if err := s.AddMerge(m); err != nil {
		t.Fatal(err)
	}
	if got := demote(t, s, m, config.MergeAuto, CauseBaseCI, ""); got == nil || got.From != "auto" || got.Level != "never" {
		t.Fatalf("demotion of an auto project = %+v, want auto to never", got)
	}
	// A project that is never by its configuration has nothing to lower.
	n := Merge{Ref: "gh:o/s#1", CR: 2, SHA: "ddd", Landed: "m5", Base: "main", Level: "auto", At: t0}
	if err := s.AddMerge(n); err != nil {
		t.Fatal(err)
	}
	if got := demote(t, s, n, config.MergeNever, CauseBaseCI, ""); got != nil {
		t.Fatalf("demotion of a never project = %+v", got)
	}
	if _, ok := read(t, s).Demoted["gh:o/s"]; ok {
		t.Fatal("a project that is never by its configuration was written as lowered")
	}
}

// A merge the state no longer keeps lowers nothing: the gate follows a merge for seven days.
func TestAMergeNoLongerKeptLowersNothing(t *testing.T) {
	now := t0
	s := open(t, state.Dir{Path: t.TempDir()}, &now)
	m := Merge{Ref: "gh:o/r#50", CR: 9, SHA: "abc", Landed: "m2", Base: "main", Level: "always", At: t0}
	if err := s.AddMerge(m); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(Keep + time.Minute)
	if got := demote(t, s, m, config.MergeAlways, CauseRevert, "r1"); got != nil {
		t.Fatalf("a revert on the eighth day lowered the level: %+v", got)
	}
	if len(read(t, s).Demoted) != 0 {
		t.Fatalf("demoted = %+v", read(t, s).Demoted)
	}
}

// Restore takes the lowered level of one project away; the project is named as its issues name it, in any case.
func TestRestoreTakesTheLoweredLevelOfAProjectAway(t *testing.T) {
	now := t0
	d := state.Dir{Path: t.TempDir()}
	s := open(t, d, &now)
	for _, m := range []Merge{
		{Ref: "gh:Owner/Repo#50", CR: 9, SHA: "abc", Landed: "m2", Base: "main", Level: "always", At: t0},
		{Ref: "gl:nas/x#3", CR: 4, SHA: "def", Landed: "m3", Base: "main", Level: "always", At: t0},
	} {
		if err := s.AddMerge(m); err != nil {
			t.Fatal(err)
		}
		demote(t, s, m, config.MergeAlways, CauseBaseCI, "")
	}
	was, err := s.Restore("gh:owner/repo")
	if err != nil || was == nil || was.Level != "auto" || was.Ref != "gh:Owner/Repo#50" {
		t.Fatalf("Restore = %+v, %v", was, err)
	}
	st := read(t, open(t, d, &now))
	if l := st.LevelOf("gh:Owner/Repo", config.MergeAlways); l != config.MergeAlways {
		t.Fatalf("level after the restore = %q, want the configured always", l)
	}
	if l := st.LevelOf("gl:nas/x", config.MergeAlways); l != config.MergeAuto {
		t.Fatalf("the other project's level = %q, want it still lowered", l)
	}
	// The merge keeps its cause: restoring does not make it count again.
	if !st.Merges[0].Failed {
		t.Fatalf("the merge lost its cause: %+v", st.Merges[0])
	}
	if was, err := s.Restore("gh:owner/repo"); err != nil || was != nil {
		t.Fatalf("a second Restore = %+v, %v, want nothing to restore", was, err)
	}
}

// A state file written before levels were lowered reads as one with none lowered.
func TestAStateWithoutLoweredLevelsIsReadAsItWas(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(d.Path, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"merges":[{"ref":"gh:o/r#50","cr":9,"sha":"abc","landed":"m2","level":"always","at":"2026-11-03T08:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(d.Path, File), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	now := t0
	st := read(t, open(t, d, &now))
	if len(st.Merges) != 1 || len(st.Demoted) != 0 || st.LevelOf("gh:o/r", config.MergeAlways) != config.MergeAlways {
		t.Fatalf("state = %+v", st)
	}
}
