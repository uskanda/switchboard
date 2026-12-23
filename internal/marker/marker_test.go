package marker

import (
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 10, 29, 5, 0, 0, 0, time.UTC)

func TestFormatAndParseRoundTrip(t *testing.T) {
	m := Marker{Host: "ubuntu-a", Session: "s-1", Run: "r-1", State: "waiting", Reason: "question", Ack: 42, At: at}
	line := m.Format()
	if !strings.HasPrefix(line, "<!-- switchboard v=1 ") || !strings.HasSuffix(line, " -->") {
		t.Fatalf("Format = %q", line)
	}
	got, ok := Parse("Question?\n\n" + line + "\n")
	if !ok {
		t.Fatalf("Parse failed on %q", line)
	}
	if got.V != 1 || got.Host != "ubuntu-a" || got.Ack != 42 || got.State != "waiting" || !got.At.Equal(at) {
		t.Fatalf("Parse = %+v", got)
	}
}

func TestParseNeedsTheMarkerOnTheLastLine(t *testing.T) {
	m := Marker{Host: "h", State: "waiting", At: at}
	if _, ok := Parse(m.Format() + "\nmore text"); ok {
		t.Fatal("a marker followed by text must not count")
	}
}

func TestParseIgnoresQuotedMarkers(t *testing.T) {
	m := Marker{Host: "h", State: "waiting", At: at}
	if _, ok := Parse("I agree\n> " + m.Format()); ok {
		t.Fatal("a quoted marker must not count")
	}
}

func TestParseIgnoresUnknownKeysAndKeepsNewerVersions(t *testing.T) {
	got, ok := Parse("<!-- switchboard v=2 host=h state=done shiny=yes at=2026-10-29T05:00:00Z -->")
	if !ok || got.V != 2 || got.Host != "h" || got.State != "done" {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
}

func TestFormatReplacesSpacesInValues(t *testing.T) {
	m := Marker{Host: "my host", State: "waiting", At: at}
	got, ok := Parse(m.Format())
	if !ok || got.Host != "my_host" {
		t.Fatalf("Parse = %+v", got)
	}
}

func TestProgressMarker(t *testing.T) {
	m, ok := Parse("progress\n\n" + Marker{Host: "desk", Run: "r-1", State: Progress, At: at}.Format())
	if !ok || m.State != "progress" || m.Run != "r-1" || !m.Transient() {
		t.Fatalf("Parse = %+v, %v", m, ok)
	}
	for state, want := range map[string]bool{"running": true, "progress": true, "attachment": true, "waiting": false, "done": false} {
		if got := (&Marker{State: state}).Transient(); got != want {
			t.Errorf("Transient(%s) = %v", state, got)
		}
	}
}

func TestModeAndQuestionNumberRoundTrip(t *testing.T) {
	claim := Marker{Host: "ubuntu-a", Run: "r-1", State: Running, Mode: ModePlan, Ack: 7, At: at}
	got, ok := Parse(claim.Format())
	if !ok || got.Mode != ModePlan || got.Q != 0 {
		t.Fatalf("claim = %+v, %v", got, ok)
	}
	asked := Marker{Host: "ubuntu-a", Run: "r-2", State: Waiting, Reason: PlanQuestions, Q: 5, At: at}
	got, ok = Parse(asked.Format())
	if !ok || got.Reason != PlanQuestions || got.Q != 5 || got.Mode != "" {
		t.Fatalf("questions = %+v, %v", got, ok)
	}
	if line := (Marker{State: Waiting, Reason: "question"}).Format(); strings.Contains(line, "mode=") || strings.Contains(line, " q=") {
		t.Fatalf("a marker without mode or q writes them: %q", line)
	}
}

func TestOldMarkerHasNoMode(t *testing.T) {
	got, ok := Parse("<!-- switchboard v=1 host=a run=r state=running ack=3 -->")
	if !ok || got.Mode != "" || got.Q != 0 {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
}

func TestQueuedMarker(t *testing.T) {
	m, ok := Parse("queued\n\n" + Marker{Host: "desk", State: Queued, Reason: QueuedHost, At: at}.Format())
	if !ok || m.State != "queued" || m.Reason != "max-parallel" || m.Host != "desk" || !m.Transient() {
		t.Fatalf("Parse = %+v, %v; want a transient queued marker", m, ok)
	}
	if QueuedProject != "project-max-parallel" {
		t.Errorf("QueuedProject = %q", QueuedProject)
	}
}

func TestDoneMarkerCarriesCommitAndChangeRequest(t *testing.T) {
	m := Marker{Host: "h", Run: "r", State: Done, At: at, SHA: "abc123", CR: 48}
	got, ok := Parse(m.Format())
	if !ok || got.SHA != "abc123" || got.CR != 48 {
		t.Fatalf("Parse(%q) = %+v", m.Format(), got)
	}
	if strings.Contains((Marker{Host: "h", State: Done, At: at}).Format(), "sha=") {
		t.Error("a marker without a commit must not write sha")
	}
}

func TestFixClaimMarker(t *testing.T) {
	m := Marker{Host: "h", Run: "r", State: Running, Reason: Fix, At: at}
	got, ok := Parse(m.Format())
	if !ok || got.Reason != "fix" || got.State != Running {
		t.Fatalf("Parse(%q) = %+v", m.Format(), got)
	}
}

// The claim of a fix run taken up from the queue after its conflict fixes ran out names its round; others do not.
func TestRequeuedFixClaimMarker(t *testing.T) {
	line := Marker{Host: "h", Run: "r", State: Running, Reason: Fix, Requeue: 2, At: at}.Format()
	if !strings.HasSuffix(line, " requeue=2 -->") {
		t.Fatalf("Format = %q", line)
	}
	got, ok := Parse(line)
	if !ok || got.Requeue != 2 || got.Reason != Fix {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
	if plain := (Marker{Host: "h", State: Running, Reason: Fix, At: at}).Format(); strings.Contains(plain, "requeue=") {
		t.Fatalf("a claim not taken up from the queue names a round: %q", plain)
	}
	q, ok := Parse("requeued\n\n" + Marker{Host: "h", Run: "r", State: Queued, Reason: Conflict, At: at}.Format())
	if !ok || q.State != Queued || q.Reason != "conflict" || !q.Transient() {
		t.Fatalf("Parse = %+v, %v", q, ok)
	}
}

// A done post of a fix run names what it fixed; other done posts, and older markers, carry no fix.
func TestDoneMarkerOfAFixRun(t *testing.T) {
	line := Marker{Host: "h", State: Done, SHA: "def", CR: 48, Fix: Conflict, At: at}.Format()
	if !strings.Contains(line, " fix=conflict") {
		t.Fatalf("Format = %q", line)
	}
	got, ok := Parse(line)
	if !ok || got.Fix != Conflict || got.SHA != "def" || got.CR != 48 {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
	plain := Marker{Host: "h", State: Done, SHA: "abc", CR: 48, At: at}.Format()
	if strings.Contains(plain, "fix=") {
		t.Fatalf("a done post of another run names a fix: %q", plain)
	}
	if old, _ := Parse("<!-- switchboard v=1 host=h state=done sha=abc cr=48 -->"); old.Fix != "" {
		t.Fatalf("an old marker reads as a fix: %+v", old)
	}
}

func TestBaseNoteMarker(t *testing.T) {
	m, ok := Parse("waits for the base\n\n" + Marker{Host: "desk", State: Note, Reason: Base, At: at}.Format())
	if !ok || m.State != "note" || m.Reason != "base" || !m.Transient() {
		t.Fatalf("Parse = %+v, %v", m, ok)
	}
	done, ok := Parse(Marker{Host: "desk", Run: "r-2", State: Done, SHA: "abc", CR: 9, Fix: Base, At: at}.Format())
	if !ok || done.Fix != "base" || done.Transient() {
		t.Fatalf("Parse = %+v, %v", done, ok)
	}
}

func TestAlignRoundTrips(t *testing.T) {
	m := Marker{State: Waiting, Reason: PlanQuestions, Q: 3, Align: true}
	got, ok := Parse("body\n" + m.Format())
	if !ok || !got.Align || got.Q != 3 || !strings.Contains(m.Format(), " align=1") {
		t.Fatalf("got %+v from %s", got, m.Format())
	}
	m.Align = false
	if strings.Contains(m.Format(), "align") {
		t.Fatalf("a marker without align writes it: %s", m.Format())
	}
}
