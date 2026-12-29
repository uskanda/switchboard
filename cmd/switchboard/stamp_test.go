package main

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

func TestStampedPutsTheTimeBeforeEveryLine(t *testing.T) {
	var buf bytes.Buffer
	at := time.Date(2026, 12, 29, 15, 4, 5, 0, time.FixedZone("JST", 9*60*60))
	w := &stamped{w: &buf, now: func() time.Time { return at }}
	fmt.Fprintf(w, "switchboard: polling %d project(s)\n", 8)
	fmt.Fprint(w, "poll: a: 502\nb: 502\n")
	fmt.Fprint(w, "half")
	at = at.Add(time.Minute)
	fmt.Fprint(w, " line\n")
	want := "2026-12-29T15:04:05+09:00 switchboard: polling 8 project(s)\n" +
		"2026-12-29T15:04:05+09:00 poll: a: 502\n" +
		"2026-12-29T15:04:05+09:00 b: 502\n" +
		"2026-12-29T15:04:05+09:00 half line\n"
	if got := buf.String(); got != want {
		t.Fatalf("log =\n%s\nwant\n%s", got, want)
	}
}

func TestStampLogLeavesTheJournalAlone(t *testing.T) {
	var buf bytes.Buffer
	t.Setenv("JOURNAL_STREAM", "8:12345")
	if w := stampLog(&buf); w != &buf {
		t.Fatal("the log is stamped under the journal, which stamps it too")
	}
	t.Setenv("JOURNAL_STREAM", "")
	if _, ok := stampLog(&buf).(*stamped); !ok {
		t.Fatal("the log is not stamped outside the journal")
	}
}
