package gatelog

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/forge/fake"
)

// Each record is set beside what became of its change request: merged as the gate judged it, merged after more
// commits, closed, or still open.
func TestTheReportSetsEachVerdictBesideWhatBecameOfTheChange(t *testing.T) {
	gh := fake.New(nil)
	gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Merged: true})
	gh.SetChange("o", "r", 10, fake.Change{Head: "new", Merged: true})
	gh.SetChange("o", "r", 11, fake.Change{Head: "ccc", Closed: true})
	gh.SetChange("o", "r", 12, fake.Change{Head: "ddd"})
	gh.SetChange("o", "r", 13, fake.Change{Head: "new"})
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	rec := func(n, cr int, sha, verdict, reason string) Record {
		return Record{At: at, Ref: "gh:o/r#" + string(rune('0'+n)), CR: cr, SHA: sha, Level: "auto", Verdict: verdict, Reason: reason}
	}
	records := []Record{
		rec(1, 9, "abc", Hold, "ci_pending"), // an earlier verdict of the same commit: only the last one counts
		rec(1, 9, "abc", Merge, ""),
		rec(2, 10, "old", Merge, ""),
		rec(3, 11, "ccc", Hold, "human_paths"),
		rec(4, 12, "ddd", Merge, ""),
		rec(5, 13, "old", Hold, "critical"),
		{At: at, Ref: "gl:nas/tools/sb#6", CR: 14, SHA: "eee", Level: "always", Verdict: Merge},
		rec(7, 99, "fff", Merge, ""),
	}
	rows := Report(context.Background(), records, map[string]forge.CI{forge.GitHub: gh})
	var got []string
	for _, r := range rows {
		got = append(got, r.Ref+" "+r.Verdict+" "+r.Since)
	}
	want := []string{
		"gh:o/r#1 merge " + MergedAsJudged,
		"gh:o/r#2 merge " + MergedChanged,
		"gh:o/r#3 hold " + Closed,
		"gh:o/r#4 merge " + OpenAsJudged,
		"gh:o/r#5 hold " + OpenChanged,
		"gl:nas/tools/sb#6 merge " + Unread,
		"gh:o/r#7 merge " + Unread,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if rows[5].Error == "" || rows[6].Error == "" {
		t.Fatalf("the rows that could not be read say why: %+v, %+v", rows[5], rows[6])
	}
	if n := gh.HeadCalls(); n != 6 {
		t.Fatalf("the change requests were read %d times, want once each (6)", n)
	}

	var out bytes.Buffer
	PrintReport(&out, rows)
	for _, line := range []string{
		"gh:o/r#1           #9      abc     auto    merge              merged as judged",
		"gh:o/r#2           #10     old     auto    merge              merged after more commits",
		"gh:o/r#3           #11     ccc     auto    hold: human_paths  closed without a merge",
		"gh:o/r#4           #12     ddd     auto    merge              open, as judged",
		"gh:o/r#5           #13     old     auto    hold: critical     open, with more commits",
		"gl:nas/tools/sb#6  #14     eee     always  merge              not read",
		"gh:o/r: 6 commits judged; the gate would have merged 4 (1 merged as judged, 1 merged after more commits, 1 still open, 1 not read) and held 2",
		"gl:nas/tools/sb: 1 commit judged; the gate would have merged 1 (1 not read) and held 0",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the report lacks the line\n%s\nin\n%s", line, out.String())
		}
	}
}

// One change request is read once, however many commits of it were judged; a forge that fails leaves the row.
func TestTheReportReadsEachChangeRequestOnce(t *testing.T) {
	gh := fake.New(nil)
	gh.SetChange("o", "r", 9, fake.Change{Head: "b", Merged: true})
	records := []Record{
		{Ref: "gh:o/r#1", CR: 9, SHA: "a", Level: "auto", Verdict: Hold, Reason: "ci_failed"},
		{Ref: "gh:o/r#1", CR: 9, SHA: "b", Level: "auto", Verdict: Merge},
	}
	rows := Report(context.Background(), records, map[string]forge.CI{forge.GitHub: gh})
	if len(rows) != 2 || rows[0].Since != MergedChanged || rows[1].Since != MergedAsJudged {
		t.Fatalf("rows = %+v", rows)
	}
	if n := gh.HeadCalls(); n != 1 {
		t.Fatalf("the change request was read %d times, want 1", n)
	}
	gh.FailHead = errors.New("boom")
	rows = Report(context.Background(), records[:1], map[string]forge.CI{forge.GitHub: gh})
	if len(rows) != 1 || rows[0].Since != Unread || !strings.Contains(rows[0].Error, "boom") {
		t.Fatalf("rows = %+v, want one that was not read", rows)
	}
}

func TestAnEmptyReportSaysSo(t *testing.T) {
	var out bytes.Buffer
	PrintReport(&out, nil)
	if !strings.Contains(out.String(), "no verdict") {
		t.Fatalf("report = %q", out.String())
	}
}

// A commit the gate merged is shown as merged by the gate, and counted apart from those it would have merged in a
// project that only records.
func TestTheReportTellsWhatTheGateMergedFromWhatItWouldHaveMerged(t *testing.T) {
	gh := fake.New(nil)
	gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Merged: true})
	gh.SetChange("o", "r", 10, fake.Change{Head: "bbb"})
	gh.SetChange("o", "r", 11, fake.Change{Head: "ccc"})
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	records := []Record{
		// While the project only recorded, the gate would have merged the commit; later it merged it.
		{At: at, Ref: "gh:o/r#1", CR: 9, SHA: "abc", Level: "always", Verdict: Merge},
		{At: at.Add(time.Hour), Ref: "gh:o/r#1", CR: 9, SHA: "abc", Level: "always", Verdict: Hold, Reason: "base_pending"},
		{At: at.Add(2 * time.Hour), Ref: "gh:o/r#1", CR: 9, SHA: "abc", Level: "always", Verdict: Merge, Merged: true},
		{At: at, Ref: "gh:o/r#2", CR: 10, SHA: "bbb", Level: "always", Verdict: Merge},
		{At: at, Ref: "gh:o/r#3", CR: 11, SHA: "ccc", Level: "always", Verdict: Hold, Reason: "daily_limit"},
	}
	rows := Report(context.Background(), records, map[string]forge.CI{forge.GitHub: gh})
	if len(rows) != 3 || !rows[0].Merged || rows[0].At != at.Add(2*time.Hour) || rows[1].Merged || rows[2].Reason != "daily_limit" {
		t.Fatalf("rows = %+v", rows)
	}
	var out bytes.Buffer
	PrintReport(&out, rows)
	for _, line := range []string{
		"gh:o/r#1  #9      abc     always  merged by the gate  merged as judged",
		"gh:o/r#2  #10     bbb     always  merge               open, as judged",
		"gh:o/r#3  #11     ccc     always  hold: daily_limit   open, as judged",
		"gh:o/r: 3 commits judged; the gate merged 1, would have merged 1 (1 still open) and held 1",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the report lacks the line\n%s\nin\n%s", line, out.String())
		}
	}
}
