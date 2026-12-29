// Package marker writes and reads the hidden line that ends every comment the agent posts:
//
//	<!-- switchboard v=1 host=<host> session=<id> run=<id> state=<state> reason=<reason> ack=<comment-id> at=<RFC3339> -->
//
// A claim made from a start label also carries mode=<plan|auto|direct>, and a post of plan questions q=<last number>.
// A plan run that skips the questions and the approval posts its plan as a claim with mode=direct reason=plan-skipped.
// A done post that names a change request carries sha=<the commit pushed> and cr=<its number>; the done post of a fix
// run also carries fix=<ci|push|conflict|base>, what it fixed. A queued comment on a paused host, and the wait of a fix run
// that hit a usage limit, carry until=<RFC3339>, when the host starts runs again; the queued comment of a run that hit
// the limit also names that run (run=), which marks the issue to resume. A change request that kept conflicting past
// the fix limit is put back in the queue with a queued comment of reason conflict that names a run (run=); the claim of
// the fix run taken up from it carries requeue=<its round>, from which the fix runs are counted again (ADR-077).
// The body of the issue a scheduled check opened, and each comment on how the check went since, carry state=check
// check=<name> reason=<failed|passed>, and digest=<what failed> when it failed (ADR-085).
// A done post also carries verify=passed when the agent ran the project's verify command for it and the command
// passed, and origin=outside when its commit was pushed from outside switchboard. The note a review run leaves
// (state=note reason=review) names the commit and the change request it read (sha=, cr=) and result=<ok|error>; with
// result=ok it also carries blocking=<count> floor=<yes|no> critical=<yes|no|unsure> single=<yes|no> (ADR-089).
// The record the inbox service's merge gate leaves on a change request it merged carries state=gate reason=merged
// with sha= and cr= (ADR-089).
// Unknown keys are ignored, so that a newer version's marker still parses.
package marker

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Version is the marker version this package writes.
const Version = 1

const prefix = "<!-- switchboard "

// Marker is the parsed content of a marker line.
type Marker struct {
	V       int
	Host    string
	Session string
	Run     string
	State   string // running (the claim of a run), progress (its progress comment), queued, waiting, done, attachment, note
	Reason  string // for waiting: question, permission, error, verify, limit, plan-questions, plan, push, ci, conflict, review; for note: base, review; for queued: the limit or the pause, or conflict for a requeued conflict fix; for running: fix on a fix run's claim, plan-skipped on the claim of a plan run's skip
	Ack     int64  // the last comment ID the run took in
	At      time.Time
	Mode    string // on a claim made from a start label: plan, auto or direct; direct on the claim of a plan run's skip
	Q       int    // on a post of plan questions: the number of its last question
	// Align, on a post of plan questions of an auto cycle, marks a round of alignment: after its answers the next
	// plan run may still skip the plan approval (ADR-080).
	Align bool
	SHA   string // on a done post: the commit pushed, whose CI the agent watches
	CR    int    // on a done post: the number of the change request
	Fix   string // on the done post of a fix run: what it fixed (CI, Push, Conflict or Base); empty on any other post
	// Until, on a queued comment of a paused host or the wait of a fix run that hit a limit: when runs start again.
	Until time.Time
	// Requeue, on the claim of a fix run taken up from the queue after the conflict fixes ran out: its round, from 1.
	Requeue int
	// Check, on an issue a scheduled check opened and its comments: the name of the check.
	Check string
	// Digest, on a failed check: a hash of what failed, to tell whether the next failure is the same.
	Digest string
	// Verify, on a done post, is VerifyPassed when the agent ran the project's verify command for that done and the
	// command passed; empty on a done the agent did not verify (ADR-089).
	Verify string
	// Origin, on a done post, is OriginOutside when its commit was pushed from outside switchboard (ADR-078); empty
	// on the done of a commit the agent pushed.
	Origin string
	// Result, on the note of a review run: ResultOK when the run's answer could be read, ResultError when not. With
	// ResultOK the note carries the answer: Blocking, the number of findings that stop a merge, Floor (Yes or No),
	// Critical (Yes, No or Unsure) and Single (Yes or No). ReviewAnswer reads them (ADR-089).
	Result   string
	Blocking *int
	Floor    string
	Critical string
	Single   string
}

// The modes a claim names, and the reasons of the waits in the plan stage.
const (
	ModePlan   = "plan"
	ModeDirect = "direct"
	// ModeAuto is a cycle that plans, unless its first plan run finds the change small and clear, or clear after a
	// round of alignment questions (plan_first: auto, ADR-080).
	ModeAuto      = "auto"
	PlanQuestions = "plan-questions"
	PlanReady     = "plan"
	// PlanSkipped marks the claim, in direct mode, that a plan run of an auto cycle posts with its plan when it skips
	// the questions and the approval; the implementing run it hands over to carries its run.
	PlanSkipped = "plan-skipped"
	// The limits a queued issue waits on: agent.max_parallel, or its project's max_parallel.
	QueuedHost    = "max-parallel"
	QueuedProject = "project-max-parallel"
	// The pauses of a host: it hit a usage limit of the AI service, or its API quota (ADR-053).
	QueuedLimit = "limit"
	QueuedQuota = "quota"
	// Fix marks the claim of a fix run; Push, CI and Conflict the waits a rejected push, a CI failure and a change
	// request conflicting with its base end in.
	Fix      = "fix"
	Push     = "push"
	CI       = "ci"
	Conflict = "conflict"
	// Base is what the note of an issue waiting for its red base branch names, and what the done post of the merge
	// of that base, once green again, fixed (ADR-075).
	Base = "base"
	// How a scheduled check went.
	CheckFailed = "failed"
	CheckPassed = "passed"
	// Review is what the note of a review run names, what the done post of a fix run started from its findings fixed,
	// and the wait those findings end in past the fix limit (ADR-089).
	Review = "review"
	// The results of a review run, and the values of its answer.
	ResultOK    = "ok"
	ResultError = "error"
	Yes         = "yes"
	No          = "no"
	Unsure      = "unsure"
	// VerifyPassed and OriginOutside are the values of a done post's verify and origin.
	VerifyPassed  = "passed"
	OriginOutside = "outside"
)

// The states a marker names.
const (
	Running  = "running"
	Progress = "progress"
	Queued   = "queued" // the comment of an issue waiting for a free slot
	Waiting  = "waiting"
	Done     = "done"
	// Attachment marks the comment that attaches the images of a done run, posted after its done post (ADR-051).
	Attachment = "attachment"
	// Note marks a comment that tells why an issue stays as it is, such as waiting for its red base (reason base);
	// it changes no state.
	Note = "note"
	// Checked marks what a scheduled check wrote: the body of its issue, or a comment there. It changes no state, and
	// the text holds output of commands: a run takes it as data.
	Checked = "check"
	// Gate marks the record the merge gate of the inbox service leaves on a change request it merged, with reason
	// Merged, the commit and the change request (ADR-089). It is on the change request, not on an issue, and says
	// nothing to a run.
	Gate = "gate"
)

// Merged is the reason of a Gate marker.
const Merged = "merged"

// Transient reports whether m marks a post that says nothing about why an issue waits or how a run ended: the claim
// of a run, its progress comment, the queued comment, the comment that attaches a run's images, a note, or the result of a scheduled check.
func (m *Marker) Transient() bool {
	return m.State == Running || m.State == Progress || m.State == Queued || m.State == Attachment || m.State == Note || m.State == Checked || m.State == Gate
}

// IsReview reports whether m marks the note of a review run.
func (m *Marker) IsReview() bool { return m.State == Note && m.Reason == Review }

// ReviewAnswer returns the number of blocking findings of the review note m, and whether m is a review note whose
// answer could be read: result=ok, and every value of the answer one of its fixed values. A note that lacks a value
// or holds another one is no answer; nothing is filled in.
func (m *Marker) ReviewAnswer() (blocking int, ok bool) {
	if !m.IsReview() || m.Result != ResultOK || m.Blocking == nil || *m.Blocking < 0 {
		return 0, false
	}
	if (m.Floor != Yes && m.Floor != No) || (m.Critical != Yes && m.Critical != No && m.Critical != Unsure) || (m.Single != Yes && m.Single != No) {
		return 0, false
	}
	return *m.Blocking, true
}

// clean keeps a value on one token: spaces become underscores and the comment terminator cannot appear.
func clean(s string) string {
	s = strings.Join(strings.Fields(s), "_")
	return strings.ReplaceAll(s, "--", "-")
}

// Format renders m as a marker line (without a trailing newline).
func (m Marker) Format() string {
	var b strings.Builder
	b.WriteString(prefix)
	fmt.Fprintf(&b, "v=%d", Version)
	add := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, " %s=%s", k, clean(v))
		}
	}
	add("host", m.Host)
	add("session", m.Session)
	add("run", m.Run)
	add("state", m.State)
	add("reason", m.Reason)
	if m.Ack != 0 {
		fmt.Fprintf(&b, " ack=%d", m.Ack)
	}
	if !m.At.IsZero() {
		fmt.Fprintf(&b, " at=%s", m.At.UTC().Format(time.RFC3339))
	}
	add("mode", m.Mode)
	if m.Q != 0 {
		fmt.Fprintf(&b, " q=%d", m.Q)
	}
	if m.Align {
		b.WriteString(" align=1")
	}
	add("sha", m.SHA)
	if m.CR != 0 {
		fmt.Fprintf(&b, " cr=%d", m.CR)
	}
	add("fix", m.Fix)
	add("verify", m.Verify)
	add("origin", m.Origin)
	add("result", m.Result)
	if m.Blocking != nil {
		fmt.Fprintf(&b, " blocking=%d", *m.Blocking)
	}
	add("floor", m.Floor)
	add("critical", m.Critical)
	add("single", m.Single)
	if !m.Until.IsZero() {
		fmt.Fprintf(&b, " until=%s", m.Until.UTC().Format(time.RFC3339))
	}
	if m.Requeue != 0 {
		fmt.Fprintf(&b, " requeue=%d", m.Requeue)
	}
	add("check", m.Check)
	add("digest", m.Digest)
	b.WriteString(" -->")
	return b.String()
}

// Parse returns the marker on the last non-blank line of body. A marker anywhere else, or inside a block quote,
// does not count.
func Parse(body string) (*Marker, bool) {
	lines := strings.Split(strings.TrimRight(body, " \t\r\n"), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if !strings.HasPrefix(last, prefix) || !strings.HasSuffix(last, "-->") {
		return nil, false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(last, prefix), "-->"))
	m := &Marker{}
	for _, field := range strings.Fields(inner) {
		k, v, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch k {
		case "v":
			m.V, _ = strconv.Atoi(v)
		case "host":
			m.Host = v
		case "session":
			m.Session = v
		case "run":
			m.Run = v
		case "state":
			m.State = v
		case "reason":
			m.Reason = v
		case "ack":
			m.Ack, _ = strconv.ParseInt(v, 10, 64)
		case "at":
			m.At, _ = time.Parse(time.RFC3339, v)
		case "mode":
			m.Mode = v
		case "align":
			m.Align = v == "1"
		case "q":
			m.Q, _ = strconv.Atoi(v)
		case "sha":
			m.SHA = v
		case "cr":
			m.CR, _ = strconv.Atoi(v)
		case "fix":
			m.Fix = v
		case "verify":
			m.Verify = v
		case "origin":
			m.Origin = v
		case "result":
			m.Result = v
		case "blocking":
			if n, err := strconv.Atoi(v); err == nil {
				m.Blocking = &n
			}
		case "floor":
			m.Floor = v
		case "critical":
			m.Critical = v
		case "single":
			m.Single = v
		case "until":
			m.Until, _ = time.Parse(time.RFC3339, v)
		case "requeue":
			m.Requeue, _ = strconv.Atoi(v)
		case "check":
			m.Check = v
		case "digest":
			m.Digest = v
		}
	}
	if m.V < 1 {
		return nil, false
	}
	return m, true
}

// CheckOf returns the marker of the scheduled check that wrote body, the text of an issue or a comment: the last line that is one.
// Text added below the marker does not hide it, so that the output above it stays data.
func CheckOf(body string) (*Marker, bool) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if m, ok := Parse(lines[i]); ok && m.State == Checked && m.Check != "" {
			return m, true
		}
	}
	return nil, false
}
