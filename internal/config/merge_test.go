package config

import (
	"strings"
	"testing"
	"time"
)

// withMerge is valid with extra lines added to its first project, and tail appended.
func withMerge(projectLines, tail string) string {
	return strings.Replace(valid, "    host: ubuntu-a\n", "    host: ubuntu-a\n"+projectLines, 1) + tail
}

func TestAProjectWithoutMergeIsNeverMerged(t *testing.T) {
	c, err := Load(write(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Projects {
		if p.MergeLevel() != MergeNever || p.Reviewed() || p.MergeObserve {
			t.Errorf("%s: level=%q reviewed=%v observe=%v, want never, false, false", p.Ref, p.MergeLevel(), p.Reviewed(), p.MergeObserve)
		}
	}
}

func TestMergeLevelsAreRead(t *testing.T) {
	for level, reviewed := range map[Merge]bool{MergeAlways: true, MergeAuto: true, MergeNever: false} {
		c, err := Load(write(t, withMerge("    merge: "+string(level)+"\n    merge_observe: true\n", "")))
		if err != nil {
			t.Fatalf("merge: %s: %v", level, err)
		}
		p := c.Projects[0]
		if p.MergeLevel() != level || p.Reviewed() != reviewed || !p.MergeObserve {
			t.Errorf("merge: %s: level=%q reviewed=%v observe=%v", level, p.MergeLevel(), p.Reviewed(), p.MergeObserve)
		}
		if c.Projects[1].MergeLevel() != MergeNever {
			t.Errorf("merge: %s on one project changed another: %q", level, c.Projects[1].MergeLevel())
		}
	}
}

func TestAnUnknownMergeLevelNamesItsProject(t *testing.T) {
	for _, v := range []string{"yes", "true", "Always", `""`} {
		_, err := Load(write(t, withMerge("    merge: "+v+"\n", "")))
		if err == nil || !strings.Contains(err.Error(), "merge must be always, auto or never") || !strings.Contains(err.Error(), "projects[0].merge") {
			t.Errorf("merge: %s: err = %v, want an error naming projects[0].merge", v, err)
		}
	}
	if c, err := Load(write(t, withMerge("    merge:\n", ""))); err != nil || c.Projects[0].MergeLevel() != MergeNever {
		t.Errorf("an empty merge key: %v, want it read as never", err)
	}
}

func TestThereIsNoMergeLevelForEveryProject(t *testing.T) {
	for _, body := range []string{"merge: always\n", "agent:\n  merge: always\n", "inbox:\n  merge: always\n", "inbox:\n  merge_gate:\n    merge: always\n"} {
		if _, err := Load(write(t, valid+body)); err == nil {
			t.Errorf("%q loads: a key outside projects set a merge level", body)
		}
	}
}

func TestMergeGateDefaults(t *testing.T) {
	c, err := Load(write(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	if g := c.Inbox.MergeGate; !g.On() || g.PerDay() != DefaultMergesPerDay || DefaultMergesPerDay != 10 {
		t.Errorf("merge_gate defaults: on=%v per day=%d, want true and 10", g.On(), g.PerDay())
	}
}

func TestMergeGateIsRead(t *testing.T) {
	c, err := Load(write(t, valid+"inbox:\n  merge_gate:\n    enabled: false\n    max_per_day: 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if g := c.Inbox.MergeGate; g.On() || g.PerDay() != 3 {
		t.Errorf("merge_gate: on=%v per day=%d, want false and 3", g.On(), g.PerDay())
	}
}

func TestMergeGateMaxPerDayBelowOneIsRefused(t *testing.T) {
	for _, v := range []string{"0", "-1"} {
		_, err := Load(write(t, valid+"inbox:\n  merge_gate:\n    max_per_day: "+v+"\n"))
		if err == nil || !strings.Contains(err.Error(), "inbox.merge_gate.max_per_day must be at least 1") {
			t.Errorf("max_per_day: %s: err = %v", v, err)
		}
	}
}

func TestReviewModelFallsBackToTheAgents(t *testing.T) {
	c, err := Load(write(t, valid+"agent:\n  model: sonnet\n  effort: high\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Agent.ModelFor(ReviewRun); got != (RunModel{Model: "sonnet", Effort: "high"}) {
		t.Errorf("review model = %+v, want the agent's", got)
	}
	c, err = Load(write(t, valid+"agent:\n  model: sonnet\n  effort: high\n  fix:\n    model: haiku\n  review:\n    model: opus\n    effort: max\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Agent.ModelFor(ReviewRun); got != (RunModel{Model: "opus", Effort: "max"}) {
		t.Errorf("review model = %+v, want opus and max", got)
	}
	if got := c.Agent.ModelFor(FixRun); got != (RunModel{Model: "haiku", Effort: "high"}) {
		t.Errorf("fix model = %+v: agent.review changed it", got)
	}
}

func TestReviewModelIsOptional(t *testing.T) {
	c, err := Load(write(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Agent.ModelFor(ReviewRun); got != (RunModel{}) {
		t.Errorf("review model = %+v, want none", got)
	}
}

func TestUnknownReviewEffortFails(t *testing.T) {
	_, err := Load(write(t, valid+"agent:\n  review:\n    effort: ultra\n"))
	if err == nil || !strings.Contains(err.Error(), "agent.review.effort") {
		t.Errorf("err = %v, want an error on agent.review.effort", err)
	}
}

// merge and merge_observe are read again with the projects; agent.review and inbox.merge_gate need a restart.
func TestWatcherAppliesMergeWithTheProjectsOnly(t *testing.T) {
	w, p := newWatcher(t, valid)
	at := time.Now().Add(time.Minute)
	save(t, p, withMerge("    merge: auto\n    merge_observe: true\n", ""), at)
	ch, err := w.Check()
	if err != nil || ch == nil {
		t.Fatalf("Check = %+v, %v; want a change", ch, err)
	}
	if len(ch.Projects) != 2 || ch.Projects[0].MergeLevel() != MergeAuto || !ch.Projects[0].MergeObserve || len(ch.Ignored) != 0 {
		t.Errorf("projects = %+v, ignored = %v: merge is not applied with the projects", ch.Projects, ch.Ignored)
	}
	save(t, p, withMerge("    merge: auto\n    merge_observe: true\n", "agent:\n  review:\n    model: opus\ninbox:\n  merge_gate:\n    max_per_day: 2\n"), at.Add(time.Minute))
	ch, err = w.Check()
	if err != nil || ch == nil {
		t.Fatalf("Check = %+v, %v; want a change", ch, err)
	}
	if got := strings.Join(ch.Ignored, ","); got != "agent,inbox" {
		t.Errorf("ignored = %q, want agent,inbox: they wait for a restart", got)
	}
}

// The levels run from always, the widest, to never, the strictest; a value that is none of the three lets nothing
// through, so it counts as never.
func TestMergeLevelsRunFromAlwaysToNever(t *testing.T) {
	for _, tc := range []struct{ a, b, stricter Merge }{
		{MergeAlways, MergeAlways, MergeAlways},
		{MergeAlways, MergeAuto, MergeAuto},
		{MergeAuto, MergeAlways, MergeAuto},
		{MergeAuto, MergeNever, MergeNever},
		{MergeNever, MergeAlways, MergeNever},
		{MergeAlways, "", MergeNever},
		{"sometimes", MergeAuto, MergeNever},
	} {
		if got := tc.a.Stricter(tc.b); got != tc.stricter {
			t.Errorf("the stricter of %q and %q = %q, want %q", tc.a, tc.b, got, tc.stricter)
		}
	}
	for level, lower := range map[Merge]Merge{MergeAlways: MergeAuto, MergeAuto: MergeNever, MergeNever: MergeNever, "": MergeNever, "sometimes": MergeNever} {
		if got := level.Lower(); got != lower {
			t.Errorf("one step below %q = %q, want %q", level, got, lower)
		}
	}
}

// A project the gate covers only records until the configuration says, in so many words, that the gate may merge:
// a forgotten line must not hand the merges over.
func TestAProjectWithMergeOnlyRecordsUnlessToldToMerge(t *testing.T) {
	for lines, observe := range map[string]bool{
		"    merge: auto\n":                           true,
		"    merge: always\n":                         true,
		"    merge: auto\n    merge_observe: true\n":  true,
		"    merge: auto\n    merge_observe: false\n": false,
	} {
		c, err := Load(write(t, withMerge(lines, "")))
		if err != nil {
			t.Fatalf("%q: %v", lines, err)
		}
		if got := c.Projects[0].MergeObserve; got != observe {
			t.Errorf("%q: observe=%v, want %v", lines, got, observe)
		}
	}
}

// The default holds after the configuration is read again, too.
func TestARereadProjectWithMergeOnlyRecords(t *testing.T) {
	w, p := newWatcher(t, valid)
	save(t, p, withMerge("    merge: auto\n", ""), time.Now().Add(time.Minute))
	ch, err := w.Check()
	if err != nil || ch == nil {
		t.Fatalf("Check = %+v, %v; want a change", ch, err)
	}
	if len(ch.Projects) != 2 || !ch.Projects[0].MergeObserve {
		t.Fatalf("reread projects = %+v, want the first to only record", ch.Projects)
	}
}
