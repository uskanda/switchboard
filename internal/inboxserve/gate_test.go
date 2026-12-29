package inboxserve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/forge/fake"
	"github.com/uskanda/switchboard/internal/gate"
	"github.com/uskanda/switchboard/internal/gatelog"
	"github.com/uskanda/switchboard/internal/gatestate"
	"github.com/uskanda/switchboard/internal/inbox"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/state"
)

// auditLog is a state.Auditor that keeps the events with their fields.
type auditLog struct {
	mu     sync.Mutex
	events []auditEvent
}

type auditEvent struct {
	name   string
	fields map[string]any
}

func (a *auditLog) Log(event string, fields map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, auditEvent{event, fields})
}

func (a *auditLog) all() []auditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]auditEvent(nil), a.events...)
}

// gateWorld is withMerges with a merge gate over the project gh:o/r.
type gateWorld struct {
	*issuesWorld
	dir   state.Dir
	audit *auditLog
	now   time.Time
	store *gatestate.Store
	push  *gatePushes
}

// gatePushes is a GateNotifier that keeps what it was told.
type gatePushes struct {
	mu      sync.Mutex
	sent    []gatePush
	demoted []gateDemotedPush
}

type gateDemotedPush struct {
	demotion inboxapi.GateDemotion
	from     string
}

type gatePush struct {
	result inboxapi.GateResult
	title  string
}

func (p *gatePushes) GateMerged(_ context.Context, r inboxapi.GateResult, title string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, gatePush{r, title})
}

func (p *gatePushes) all() []gatePush {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]gatePush(nil), p.sent...)
}

func (p *gatePushes) GateDemoted(_ context.Context, d inboxapi.GateDemotion, from string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.demoted = append(p.demoted, gateDemotedPush{d, from})
}

func (p *gatePushes) lowered() []gateDemotedPush {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]gateDemotedPush(nil), p.demoted...)
}

func green(name string) forge.Check {
	return forge.Check{Name: name, Done: true, Conclusion: forge.Success}
}

// withGate is withMerges with a merge gate over a project that only records: the project gh:o/r has merge level and
// merge_observe, and the done issue gh:o/r#50 meets every condition of the gate. Its pull request 9 is open on main
// at "abc", reviewed, with one ordinary file, and the CI of the commit and of main passed.
func withGate(t *testing.T, level config.Merge) *gateWorld {
	t.Helper()
	w := &gateWorld{issuesWorld: withMerges(t), dir: state.Dir{Path: t.TempDir()}, audit: &auditLog{},
		now: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), push: &gatePushes{}}
	w.cfg.TrustedAuthors.GitHub = []string{"me"}
	w.cfg.Projects[0].Merge = level
	w.cfg.Projects[0].MergeObserve = true
	w.cfg.Projects[0].BaseBranch = "main"
	zero := 0
	w.gh.PostAs = "bot"
	w.gh.PostComment(ctx, ref50, "### Review\n\nNothing stops a merge.\n\n"+marker.Marker{Host: "here", Run: "v", State: marker.Note,
		Reason: marker.Review, SHA: "abc", CR: 9, Result: marker.ResultOK, Blocking: &zero, Floor: marker.No, Critical: marker.No, Single: marker.Yes}.Format())
	w.gh.PostAs = "me"
	w.gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "main"})
	w.gh.SetChangeFiles("o", "r", 9, forge.ChangeSet{Base: "main", Head: "abc", Files: []forge.ChangedFile{{Path: "src/a.go", Added: 3}}})
	w.gh.SetChecks("o", "r", "abc", green("verify"))
	w.gh.SetBranchHead("o", "r", "main", "m1")
	w.gh.SetChecks("o", "r", "m1", green("verify"))
	w.srv.Now = func() time.Time { return w.now }
	w.srv.CI = map[string]forge.CI{forge.GitHub: w.gh, forge.GitLab: w.gl}
	w.srv.Audit = w.audit
	w.restart()
	w.srv.GateNotify = w.push
	return w
}

// restart gives the service the gate of one that just started: it knows only what the state directory keeps.
func (w *gateWorld) restart() {
	w.store = gatestate.Open(w.dir)
	w.store.Now = func() time.Time { return w.now }
	w.srv.Gate = &Gate{Changes: map[string]forge.Changes{forge.GitHub: w.gh, forge.GitLab: w.gl}, Log: gatelog.Open(w.dir),
		State: w.store, Records: map[string]forge.MergeRecords{forge.GitHub: w.gh, forge.GitLab: w.gl}, PerDay: 10}
}

// round lists the forges and lets the gate judge that listing, as RunGate does after each listing.
func (w *gateWorld) round(t *testing.T) {
	t.Helper()
	w.srv.mu.Lock()
	w.srv.cached = nil
	w.srv.mu.Unlock()
	w.list(t)
	select {
	case in := <-w.srv.Gate.listings:
		w.srv.gateRound(ctx, in)
	default:
		t.Fatal("the listing was not handed to the gate")
	}
}

func (w *gateWorld) gate(t *testing.T) *inboxapi.Gate {
	t.Helper()
	it := doneItem(w.list(t))
	if it == nil {
		t.Fatal("gh:o/r#50 is not listed")
	}
	return it.Gate
}

func (w *gateWorld) records(t *testing.T) []gatelog.Record {
	t.Helper()
	recs, err := gatelog.Read(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// In a project that only records, a change that meets every condition is held for observe, and the record says the
// gate would merge it.
func TestAChangeTheGateWouldMergeIsRecordedAndHeld(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	if g := w.gate(t); g == nil || g.Level != "auto" || g.Verdict != inboxapi.GateHold || g.Reason != NotJudged {
		t.Fatalf("before the gate judged: %+v", g)
	}
	w.round(t)
	g := w.gate(t)
	if g == nil || g.Level != "auto" || g.Verdict != inboxapi.GateHold || g.Reason != gate.Observe || !g.At.Equal(w.now) {
		t.Fatalf("gate = %+v, want a hold for observe at %s", g, w.now)
	}
	recs := w.records(t)
	want := gatelog.Record{At: w.now, Ref: "gh:o/r#50", CR: 9, SHA: "abc", Level: "auto", Verdict: gatelog.Merge}
	if len(recs) != 1 || recs[0] != want {
		t.Fatalf("records = %+v, want %+v", recs, want)
	}
	if c, _ := w.gh.ChangeState("o", "r", 9); c.Merged {
		t.Fatal("the gate merged the pull request of a project that only records")
	}
	if in := w.list(t); len(in.GateResults) != 0 || len(w.push.all()) != 0 {
		t.Fatalf("a project that only records: gate_results = %+v, %d notification(s)", in.GateResults, len(w.push.all()))
	}
	if st := w.list(t).GateState; st == nil || !st.Running || st.Stopped != "" {
		t.Fatalf("gate_state = %+v, want running", st)
	}
}

func TestTheListingGivesTheReasonTheGateHoldsFor(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.gh.SetChecks("o", "r", "abc", green("verify"), forge.Check{Name: "e2e"})
	w.round(t)
	g := w.gate(t)
	if g == nil || g.Level != "auto" || g.Verdict != inboxapi.GateHold || g.Reason != gate.CIPending {
		t.Fatalf("gate = %+v, want a hold for %s", g, gate.CIPending)
	}
	// The detail carries the same.
	rec := w.do(http.MethodGet, "/v1/issue?ref=gh:o/r%2350", nil)
	var d inboxapi.Detail
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.Gate == nil || *d.Gate != *g {
		t.Fatalf("detail: %d gate = %+v, want %+v", rec.Code, d.Gate, g)
	}
	// The CI ends without a change of the issue: the next listing sees it.
	w.gh.SetChecks("o", "r", "abc", green("verify"), green("e2e"))
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Observe || !g.At.Equal(w.now) {
		t.Fatalf("after the CI passed: %+v", g)
	}
}

func TestAProjectTheGateDoesNotCoverHasNoGate(t *testing.T) {
	w := withGate(t, config.MergeNever)
	w.round(t)
	in := w.list(t)
	if it := doneItem(in); it == nil || it.Gate != nil {
		t.Fatalf("item = %+v, want no gate", it)
	}
	if in.GateState != nil {
		t.Fatalf("gate_state = %+v, want none when no project is covered", in.GateState)
	}
	if n := w.gh.ThreadCalls(); n != 0 {
		t.Fatalf("the gate read %d thread(s) of a project it does not cover", n)
	}
	rec := w.do(http.MethodGet, "/v1/issue?ref=gh:o/r%2350", nil)
	var d inboxapi.Detail
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.Gate != nil {
		t.Fatalf("detail: %d gate = %+v, want none", rec.Code, d.Gate)
	}
}

// A gate that is off for the whole service says so without reading the forge.
func TestAGateThatIsOffJudgesNothing(t *testing.T) {
	for off, reason := range map[string]string{inboxapi.GateStoppedConfig: gate.Stopped, inboxapi.GateStoppedShared: gate.SharedInbox} {
		t.Run(off, func(t *testing.T) {
			w := withGate(t, config.MergeAlways)
			w.srv.Gate.Off = off
			w.round(t)
			if g := w.gate(t); g == nil || g.Level != "always" || g.Verdict != inboxapi.GateHold || g.Reason != reason {
				t.Fatalf("gate = %+v, want a hold for %s", g, reason)
			}
			if st := w.list(t).GateState; st == nil || st.Running || st.Stopped != off {
				t.Fatalf("gate_state = %+v, want stopped for %s", st, off)
			}
			if n := w.gh.ThreadCalls() + w.gh.FileCalls(); n != 0 {
				t.Fatalf("the gate read the forge %d time(s) while off", n)
			}
			if recs := w.records(t); len(recs) != 0 {
				t.Fatalf("records = %+v, want none", recs)
			}
		})
	}
}

// The audit log and the gate's log get one entry for each change of the verdict, not one for each look.
func TestAVerdictIsWrittenOnlyWhenItChanges(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.gh.SetChecks("o", "r", "abc", forge.Check{Name: "verify"})
	for range 3 {
		w.round(t)
		w.now = w.now.Add(time.Minute)
	}
	w.gh.SetChecks("o", "r", "abc", green("verify"))
	for range 3 {
		w.round(t)
		w.now = w.now.Add(time.Minute)
	}
	events := w.audit.all()
	if len(events) != 2 {
		t.Fatalf("audit = %+v, want 2 entries", events)
	}
	for i, reason := range []string{gate.CIPending, gate.Observe} {
		e := events[i]
		want := map[string]any{"issue": "gh:o/r#50", "cr": 9, "sha": "abc", "level": "auto", "reason": reason}
		if e.name != "gate.hold" || len(e.fields) != len(want) {
			t.Fatalf("audit[%d] = %+v, want gate.hold with %v", i, e, want)
		}
		for k, v := range want {
			if e.fields[k] != v {
				t.Fatalf("audit[%d].%s = %v, want %v", i, k, e.fields[k], v)
			}
		}
	}
	recs := w.records(t)
	if len(recs) != 2 || recs[0].Verdict != gatelog.Hold || recs[0].Reason != gate.CIPending || recs[1].Verdict != gatelog.Merge || recs[1].Reason != "" {
		t.Fatalf("records = %+v, want a hold for ci_pending, then a merge", recs)
	}
}

// A service that starts again does not write the verdict it already wrote.
func TestARestartDoesNotRecordTheSameVerdictAgain(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.round(t)
	first := w.now
	w.now = w.now.Add(time.Hour)
	w.restart()
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	w.srv.Interval = time.Hour
	go w.srv.RunGate(c)
	deadline := time.Now().Add(5 * time.Second)
	for w.gate(t).Reason != gate.Observe && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if g := w.gate(t); g.Reason != gate.Observe {
		t.Fatalf("after the restart: %+v", g)
	}
	if recs := w.records(t); len(recs) != 1 {
		t.Fatalf("records = %+v, want the one of before the restart", recs)
	}
	// The listing still says when the gate reached the verdict, not when the service started.
	if g := w.gate(t); !g.At.Equal(first) {
		t.Fatalf("judged at %s, want %s", g.At, first)
	}
}

// What nothing on the issue would change is looked at again after GateRecheck, not at every listing.
func TestAVerdictThatStandsIsLookedAtAgainAfterAWhile(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.round(t)
	bases := w.gh.BranchCalls()
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if n := w.gh.BranchCalls() - bases; n != 0 {
		t.Fatalf("a minute later the gate read the base branch %d time(s), want 0", n)
	}
	// The pull request is given another base on the forge, which leaves the issue as it was.
	w.gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "release"})
	w.now = w.now.Add(GateRecheck)
	w.round(t)
	if g := w.gate(t); g.Reason != gate.WrongBase {
		t.Fatalf("after GateRecheck: %+v, want a hold for %s", g, gate.WrongBase)
	}
}

// A change of the issue is seen at the next listing.
func TestAChangedIssueIsJudgedAtTheNextListing(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.round(t)
	w.gh.AddComment(ref50, "One more thing.", w.me)
	w.now = w.now.Add(time.Minute)
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Instruction {
		t.Fatalf("gate = %+v, want a hold for %s", g, gate.Instruction)
	}
}

// A forge whose rate limit is used up is left alone until the limit resets.
func TestTheGateWaitsForARateLimitToEnd(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.gh.FailCI = &forge.RateLimitError{Reset: w.now.Add(10 * time.Minute), Err: errors.New("limited")}
	w.round(t)
	if g := w.gate(t); g.Reason != NotJudged {
		t.Fatalf("gate = %+v, want %s", g, NotJudged)
	}
	threads := w.gh.ThreadCalls()
	w.gh.FailCI = nil
	w.now = w.now.Add(5 * time.Minute)
	w.round(t)
	if n := w.gh.ThreadCalls() - threads; n != 0 {
		t.Fatalf("the gate read %d thread(s) before the limit reset", n)
	}
	w.now = w.now.Add(6 * time.Minute)
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Observe {
		t.Fatalf("after the reset: %+v", g)
	}
}

// An issue that left the listing is forgotten: when it is done again, it is judged and recorded anew.
func TestAnIssueThatLeftTheListingIsForgotten(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.round(t)
	w.gh.SetLabels(ctx, ref50, []string{"agent:waiting"})
	w.now = w.now.Add(time.Minute)
	w.round(t)
	w.srv.Gate.mu.Lock()
	n := len(w.srv.Gate.verdicts)
	w.srv.Gate.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d verdict(s) kept of an issue that is no longer done", n)
	}
}

// The gate judges with no page listening: RunGate keeps the forges read while a project is covered.
func TestTheGateJudgesWithNoOneListening(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.srv.Interval = 20 * time.Millisecond
	// The clock runs, and a verdict that stands is looked at again at once.
	w.srv.Now = time.Now
	w.srv.Gate.Recheck = time.Millisecond
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	go w.srv.RunGate(c)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if recs, _ := gatelog.Read(w.dir); len(recs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	recs := w.records(t)
	if len(recs) != 1 || recs[0].Verdict != gatelog.Merge {
		t.Fatalf("records = %+v, want the verdict of gh:o/r#50", recs)
	}
	// The CI of the base fails with no change of the issue and no page open: the gate sees it.
	w.gh.SetChecks("o", "r", "m1", forge.Check{Name: "verify", Done: true, Conclusion: forge.Failure})
	for time.Now().Before(deadline) {
		if recs, _ := gatelog.Read(w.dir); len(recs) > 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if recs := w.records(t); len(recs) != 2 || recs[1].Reason != gate.BaseRed {
		t.Fatalf("records = %+v, want a second one for %s", recs, gate.BaseRed)
	}
}

// Without a project the gate covers, and while the gate is off, RunGate keeps no reads going.
func TestTheGateKeepsNoReadsGoingWithNothingToJudge(t *testing.T) {
	for name, set := range map[string]func(w *gateWorld){
		"no project covered": func(w *gateWorld) { w.cfg.Projects[0].Merge = config.MergeNever },
		"off":                func(w *gateWorld) { w.srv.Gate.Off = inboxapi.GateStoppedConfig },
	} {
		t.Run(name, func(t *testing.T) {
			w := withGate(t, config.MergeAuto)
			set(w)
			w.srv.Interval = 10 * time.Millisecond
			c, cancel := context.WithCancel(ctx)
			defer cancel()
			go w.srv.RunGate(c)
			time.Sleep(100 * time.Millisecond)
			w.srv.subMu.Lock()
			watching := w.srv.watching
			w.srv.subMu.Unlock()
			if watching != 0 {
				t.Fatalf("the gate keeps the forges read with nothing to judge")
			}
		})
	}
}

// A new configuration starts and ends the reads the gate keeps going.
func TestANewConfigurationStartsAndEndsTheGatesReads(t *testing.T) {
	w := withGate(t, config.MergeNever)
	w.srv.Interval = time.Hour
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	go w.srv.RunGate(c)
	watching := func() int {
		w.srv.subMu.Lock()
		defer w.srv.subMu.Unlock()
		return w.srv.watching
	}
	wait := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for watching() != want && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := watching(); got != want {
			t.Fatalf("watching = %d, want %d", got, want)
		}
	}
	// RunGate has looked at the configuration once it took its context.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w.srv.Gate.mu.Lock()
		started := w.srv.Gate.run != nil
		w.srv.Gate.mu.Unlock()
		if started {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	wait(0)
	reload := func(level config.Merge) {
		cfg := *w.cfg
		cfg.Projects = append([]config.Project(nil), w.cfg.Projects...)
		cfg.Projects[0].Merge = level
		w.srv.Reload(&cfg, &inbox.Inbox{Config: &cfg, Forges: map[string]forge.Forge{forge.GitHub: w.gh, forge.GitLab: w.gl}})
	}
	reload(config.MergeAuto)
	wait(1)
	reload(config.MergeAuto)
	wait(1)
	reload(config.MergeNever)
	wait(0)
}

// A verdict that rests on a read that failed is looked at again after GateRetry, not after the long recheck.
func TestAVerdictFromAFailedReadIsLookedAtAgainSoon(t *testing.T) {
	w := withGate(t, config.MergeAuto)
	w.gh.FailChanges = errors.New("timeout")
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Unreadable {
		t.Fatalf("gate = %+v, want a hold for %s", g, gate.Unreadable)
	}
	w.gh.FailChanges = nil
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Unreadable {
		t.Fatalf("at the next listing: gate = %+v, want the verdict kept until GateRetry passed", g)
	}
	w.now = w.now.Add(GateRetry)
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Observe {
		t.Fatalf("after GateRetry: gate = %+v, want %s", g, gate.Observe)
	}
}

// A new configuration may change what the gate judges by, such as the paths a person merges: every verdict is looked
// at again at the next listing.
func TestANewConfigurationIsJudgedByAtTheNextListing(t *testing.T) {
	w := withGate(t, config.MergeAlways)
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Observe {
		t.Fatalf("gate = %+v, want %s", g, gate.Observe)
	}
	cfg := *w.cfg
	cfg.Projects = append([]config.Project(nil), w.cfg.Projects...)
	cfg.Projects[0].ProtectedPathsExtra = []string{"src"}
	w.srv.Reload(&cfg, &inbox.Inbox{Config: &cfg, Forges: map[string]forge.Forge{forge.GitHub: w.gh, forge.GitLab: w.gl}})
	w.round(t)
	if g := w.gate(t); g.Reason != gate.Floor {
		t.Fatalf("after the new configuration: gate = %+v, want a hold for %s", g, gate.Floor)
	}
}
