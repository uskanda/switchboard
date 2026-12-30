package gatestate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
