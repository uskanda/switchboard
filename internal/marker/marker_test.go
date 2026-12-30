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

// A done post tells that the verify command passed for it, and that its commit was pushed from outside switchboard;
// other done posts, and older markers, carry neither (ADR-089).
func TestDoneMarkerCarriesVerifyAndOrigin(t *testing.T) {
	line := Marker{Host: "h", State: Done, SHA: "def", CR: 9, Verify: VerifyPassed, At: at}.Format()
	if !strings.Contains(line, " verify=passed") || strings.Contains(line, "origin=") {
		t.Fatalf("Format = %q", line)
	}
	if got, ok := Parse(line); !ok || got.Verify != "passed" || got.Origin != "" {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
	line = Marker{Host: "h", State: Done, SHA: "8739520", CR: 9, Origin: OriginOutside, At: at}.Format()
	if !strings.Contains(line, " origin=outside") || strings.Contains(line, "verify=") {
		t.Fatalf("Format = %q", line)
	}
	if got, ok := Parse(line); !ok || got.Origin != "outside" || got.Verify != "" || got.Transient() {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
	old, ok := Parse("<!-- switchboard v=1 host=h state=done sha=abc cr=48 fix=ci -->")
	if !ok || old.Verify != "" || old.Origin != "" || old.Fix != "ci" || old.SHA != "abc" {
		t.Fatalf("an old marker reads differently: %+v, %v", old, ok)
	}
}

// The note of a review run changes no state: the done post before it stays the agent's latest state post, also for a
// version that does not know the note's keys (ADR-089).
func TestReviewNoteMarker(t *testing.T) {
	zero := 0
	line := Marker{Host: "h", Run: "r", State: Note, Reason: Review, SHA: "def", CR: 9, Result: ResultOK,
		Blocking: &zero, Floor: No, Critical: No, Single: Yes, At: at}.Format()
	for _, want := range []string{" state=note reason=review ", " sha=def cr=9 ", " result=ok blocking=0 floor=no critical=no single=yes"} {
		if !strings.Contains(line, want) {
			t.Fatalf("Format = %q, lacks %q", line, want)
		}
	}
	got, ok := Parse("summary\n\n" + line)
	if !ok || !got.IsReview() || !got.Transient() || got.SHA != "def" || got.CR != 9 {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
	if n, ok := got.ReviewAnswer(); !ok || n != 0 || got.Floor != No || got.Critical != No || got.Single != Yes {
		t.Fatalf("ReviewAnswer = %d, %v of %+v", n, ok, got)
	}
	two := 2
	got, _ = Parse(Marker{State: Note, Reason: Review, SHA: "def", CR: 9, Result: ResultOK, Blocking: &two, Floor: Yes, Critical: Unsure, Single: No}.Format())
	if n, ok := got.ReviewAnswer(); !ok || n != 2 {
		t.Fatalf("ReviewAnswer = %d, %v of %+v", n, ok, got)
	}
}

// A review run that gave no answer says so and carries none of the answer's values.
func TestReviewNoteWithoutAnAnswer(t *testing.T) {
	line := Marker{Host: "h", Run: "r", State: Note, Reason: Review, SHA: "def", CR: 9, Result: ResultError, At: at}.Format()
	for _, k := range []string{"blocking=", "floor=", "critical=", "single="} {
		if strings.Contains(line, k) {
			t.Fatalf("Format = %q: a note without an answer carries %s", line, k)
		}
	}
	got, ok := Parse(line)
	if !ok || !got.IsReview() || got.Result != "error" {
		t.Fatalf("Parse = %+v, %v", got, ok)
	}
	if _, ok := got.ReviewAnswer(); ok {
		t.Fatal("a note without an answer reads as an answer")
	}
}

// Only a note whose every value is one of the fixed values is an answer: nothing is filled in.
func TestReviewAnswerNeedsEveryValue(t *testing.T) {
	const head = "<!-- switchboard v=1 host=h state=note reason=review sha=def cr=9 "
	for _, tail := range []string{
		"result=ok floor=no critical=no single=yes -->",                // no blocking
		"result=ok blocking=x floor=no critical=no single=yes -->",     // not a number
		"result=ok blocking=-1 floor=no critical=no single=yes -->",    // negative
		"result=ok blocking=0 critical=no single=yes -->",              // no floor
		"result=ok blocking=0 floor=maybe critical=no single=yes -->",  // floor is yes or no
		"result=ok blocking=0 floor=no critical=fine single=yes -->",   // critical is yes, no or unsure
		"result=ok blocking=0 floor=no critical=no -->",                // no single
		"result=ok blocking=0 floor=no critical=no single=unsure -->",  // single is yes or no
		"result=passed blocking=0 floor=no critical=no single=yes -->", // an unknown result
		"blocking=0 floor=no critical=no single=yes -->",               // no result
	} {
		m, ok := Parse(head + tail)
		if !ok || !m.IsReview() {
			t.Fatalf("%s: Parse = %+v, %v", tail, m, ok)
		}
		if _, ok := m.ReviewAnswer(); ok {
			t.Errorf("%s reads as an answer", tail)
		}
	}
	m, _ := Parse(strings.Replace(head, "state=note reason=review", "state=note reason=base", 1) + "result=ok blocking=0 floor=no critical=no single=yes -->")
	if _, ok := m.ReviewAnswer(); ok || m.IsReview() {
		t.Error("another note reads as a review")
	}
}
