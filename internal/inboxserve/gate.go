package inboxserve

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/gate"
	"github.com/uskanda/switchboard/internal/gatelog"
	"github.com/uskanda/switchboard/internal/inbox"
)

// GateRecheck is how long a verdict stands that nothing on the issue itself would change, before the gate looks
// again: a change request retargeted or reopened on the forge leaves the issue as it was.
const GateRecheck = 10 * time.Minute

// GateRetry is how long the gate leaves a verdict that rests on a read the forge did not answer.
const GateRetry = time.Minute

// GateRoundTimeout bounds the judgments of one listing.
const GateRoundTimeout = 2 * time.Minute

// NotJudged is the reason on a done issue the gate has not judged yet: the service just started, or the forge could
// not be read.
const NotJudged = "not_judged"

// GateJudger is what the merge gate needs of the inbox: *inbox.Inbox tells which projects the gate covers, and
// judges a done issue.
type GateJudger interface {
	GateCovers() bool
	GateLevel(ref forge.IssueRef) config.Merge
	GateJudge(ctx context.Context, src inbox.GateSource, ref forge.IssueRef, level config.Merge, stamp string) (*inbox.GateJudgment, error)
}

// Gate is the merge gate of the inbox service (ADR-089): it judges the done issues of the projects whose merge is
// always or auto, each time the forges are listed, and keeps what it decided. In this version it only records: it
// merges nothing, and a change request it would merge is shown as held for gate.Observe.
type Gate struct {
	// Off is why the gate judges nothing, for the whole service: inboxapi.GateStoppedConfig or GateStoppedShared;
	// empty when it runs. It is read from the configuration at the start and stays until a restart.
	Off string
	// Changes reads, by forge kind, what change requests change and the rules on base branches, with the inbox
	// token. The CI is read with Server.CI.
	Changes map[string]forge.Changes
	// Log keeps the verdicts for switchboard inbox gate report; nil keeps none.
	Log *gatelog.Log
	// Recheck replaces GateRecheck when set.
	Recheck time.Duration

	once     sync.Once
	listings chan *inboxapi.Inbox
	reads    *inbox.GateReads

	mu        sync.Mutex
	verdicts  map[string]gateVerdict    // by issue ref
	logged    map[string]gatelog.Record // the last record written for each issue
	limited   map[string]time.Time      // forge kind -> when its rate limit ends
	run       context.Context           // RunGate's, while it runs
	stopWatch context.CancelFunc        // ends the reads the gate keeps going, while a project is covered
}

// gateVerdict is what the gate decided on one issue.
type gateVerdict struct {
	stamp   string // the issue as the listing showed it when it was judged
	sha     string
	cr      int
	level   config.Merge
	merge   bool
	reason  string
	unread  bool      // it rests on a read the forge did not answer
	at      time.Time // when the gate first reached this verdict
	checked time.Time // when it last looked
}

// due reports whether the gate looks at the issue of v again at now, having judged it as stamp at level before:
// when the listing shows the issue changed or its project's level did, at every listing for a reason that ends by
// itself, after GateRetry for a read that failed, and after recheck otherwise.
func (v gateVerdict) due(stamp string, level config.Merge, now time.Time, recheck time.Duration) bool {
	since := now.Sub(v.checked)
	switch {
	case stamp == "" || v.stamp != stamp || v.level != level:
		return true
	case eachRound[v.reason]:
		return true
	case v.unread && since >= GateRetry:
		return true
	}
	return since >= recheck
}

// gateStale makes the gate look at every issue again at the next listing: a new configuration may change what it
// judges by, such as the base branch or the paths a person merges.
func (s *Server) gateStale() {
	g := s.Gate
	if g == nil {
		return
	}
	g.init()
	g.mu.Lock()
	defer g.mu.Unlock()
	for ref, v := range g.verdicts {
		v.stamp = ""
		g.verdicts[ref] = v
	}
}

func (g *Gate) init() {
	g.once.Do(func() {
		g.listings = make(chan *inboxapi.Inbox, 1)
		g.reads = inbox.NewGateReads()
		g.verdicts = map[string]gateVerdict{}
		g.logged = map[string]gatelog.Record{}
		g.limited = map[string]time.Time{}
	})
}

// gateJudger is the inbox as the gate uses it, nil when the service has no gate or its inbox does not judge.
func (s *Server) gateJudger() GateJudger {
	if s.Gate == nil {
		return nil
	}
	gj, _ := s.inbox().(GateJudger)
	return gj
}

// RunGate judges, until ctx ends, the done issues of the projects the gate covers, after each listing of the
// forges. While a project is covered and the gate is not off, it keeps the forges listed every interval, whether or
// not a page listens.
func (s *Server) RunGate(ctx context.Context) {
	g := s.Gate
	if g == nil {
		return
	}
	g.init()
	if g.Log != nil {
		// What was written before a restart is not written again.
		recs, err := g.Log.Records()
		if err != nil {
			s.logf("gate: %v", err)
		}
		g.mu.Lock()
		for _, r := range recs {
			g.logged[r.Ref] = r
		}
		g.mu.Unlock()
	}
	g.mu.Lock()
	g.run = ctx
	g.mu.Unlock()
	s.watchGate()
	for {
		select {
		case <-ctx.Done():
			return
		case in := <-g.listings:
			s.gateRound(ctx, in)
		}
	}
}

// watchGate starts or ends the reads the gate keeps going, after the start and after each new configuration: they
// run while RunGate does, the gate is not off, and a project is covered.
func (s *Server) watchGate() {
	g := s.Gate
	gj := s.gateJudger()
	if g == nil {
		return
	}
	want := gj != nil && g.Off == "" && gj.GateCovers()
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.run == nil || g.run.Err() != nil:
	case want && g.stopWatch == nil:
		ctx, cancel := context.WithCancel(g.run)
		g.stopWatch = cancel
		s.Watch(ctx)
	case !want && g.stopWatch != nil:
		g.stopWatch()
		g.stopWatch = nil
	}
}

// gateOffer hands a listing just read to RunGate, replacing one it has not taken yet. Call it with s.mu held, which
// keeps the offers one at a time.
func (s *Server) gateOffer(in *inboxapi.Inbox) {
	if s.Gate == nil {
		return
	}
	s.Gate.init()
	offer(s.Gate.listings, in)
}

// stampOf names a listed issue as the forge showed it: while it is the same, the issue's thread has not changed.
func stampOf(it inboxapi.Item) string {
	if it.UpdatedAt == nil {
		return ""
	}
	return it.UpdatedAt.UTC().Format(time.RFC3339Nano) + "/" + strconv.Itoa(it.Notes) + "/" + it.ChangeSHA
}

// eachRound are the reasons that end without a change of the issue: the CI finishes, the forge finishes computing,
// the base branch turns green. The gate looks again at every listing.
var eachRound = map[string]bool{gate.CIPending: true, gate.Computing: true, gate.BaseRed: true}

// gateRound judges the done issues of in that are due: those not judged yet, those the listing shows changed, those
// held for a reason that ends by itself, and those not looked at for GateRecheck.
func (s *Server) gateRound(ctx context.Context, in *inboxapi.Inbox) {
	g := s.Gate
	gj := s.gateJudger()
	if gj == nil || g.Off != "" || !gj.GateCovers() {
		return
	}
	g.init()
	ctx, cancel := context.WithTimeout(ctx, GateRoundTimeout)
	defer cancel()
	g.reads.NewRound()
	now := s.now()
	recheck := g.Recheck
	if recheck <= 0 {
		recheck = GateRecheck
	}
	listed := map[string]bool{}
	whole, changed := len(in.Errors) == 0, false
	for _, it := range in.Items {
		if it.State != inbox.Done {
			continue
		}
		ref, err := s.inbox().ParseRef(it.Ref)
		if err != nil {
			continue
		}
		level := gj.GateLevel(ref)
		if level != config.MergeAlways && level != config.MergeAuto {
			continue
		}
		listed[it.Ref] = true
		if ctx.Err() != nil {
			whole = false
			continue
		}
		stamp := stampOf(it)
		g.mu.Lock()
		v, judged := g.verdicts[it.Ref]
		until := g.limited[ref.Kind()]
		g.mu.Unlock()
		if now.Before(until) {
			continue // the forge's rate limit is used up: nothing is read until it resets
		}
		if judged && !v.due(stamp, level, now, recheck) {
			continue
		}
		c, cancel := context.WithTimeout(ctx, FetchTimeout)
		j, err := gj.GateJudge(c, inbox.GateSource{CI: s.CI[ref.Kind()], Changes: g.Changes[ref.Kind()], Reads: g.reads}, ref, level, stamp)
		cancel()
		var rl *forge.RateLimitError
		switch {
		case errors.Is(err, inbox.ErrNotDone):
			// The listing is behind the issue; the next one leaves it out.
			g.mu.Lock()
			delete(g.verdicts, it.Ref)
			g.mu.Unlock()
			changed = changed || judged
			continue
		case errors.As(err, &rl):
			g.mu.Lock()
			g.limited[ref.Kind()] = rl.Reset
			g.mu.Unlock()
			continue
		case err != nil:
			s.logf("gate: %s: %v", it.Ref, err)
			continue
		}
		if s.gateKeep(it.Ref, stamp, j, now) {
			changed = true
		}
	}
	if whole {
		// An issue that left the listing was merged, closed or taken up again: what was kept of it is of no use.
		g.mu.Lock()
		for ref := range g.verdicts {
			if !listed[ref] {
				delete(g.verdicts, ref)
			}
		}
		for ref := range g.logged {
			if !listed[ref] {
				delete(g.logged, ref)
			}
		}
		g.mu.Unlock()
		g.reads.Keep(listed)
	}
	if changed {
		s.listingChanged()
	}
}

// gateKeep keeps the judgment j of the issue ref, and writes it to the audit log and to the gate's log when it
// differs from the last one written for the issue. It reports whether what a listing shows of the issue changed.
func (s *Server) gateKeep(ref, stamp string, j *inbox.GateJudgment, now time.Time) bool {
	g := s.Gate
	v := gateVerdict{stamp: stamp, sha: j.SHA, cr: j.CR, level: j.Level, merge: j.Merge, reason: j.Reason, unread: j.Unread, at: now, checked: now}
	rec := gatelog.Record{At: now, Ref: ref, CR: j.CR, SHA: j.SHA, Level: string(j.Level), Verdict: gatelog.Hold, Reason: j.Reason}
	if j.Merge {
		rec.Verdict, rec.Reason = gatelog.Merge, ""
	}
	g.mu.Lock()
	old, had := g.verdicts[ref]
	same := had && old.sha == v.sha && old.cr == v.cr && old.level == v.level && old.merge == v.merge && old.reason == v.reason
	if same {
		v.at = old.at
	}
	g.verdicts[ref] = v
	last, wrote := g.logged[ref]
	write := !wrote || last.CR != rec.CR || last.SHA != rec.SHA || last.Level != rec.Level || last.Verdict != rec.Verdict || last.Reason != rec.Reason
	if write {
		g.logged[ref] = rec
	} else if !had {
		// The service started again: the verdict stands since it was written.
		v.at = last.At
		g.verdicts[ref] = v
	}
	g.mu.Unlock()
	if write {
		if s.Audit != nil {
			// The issue, the change request, the commit, the level and the reason, and nothing a person or a run wrote.
			s.Audit.Log("gate.hold", map[string]any{"issue": ref, "cr": j.CR, "sha": j.SHA, "level": string(j.Level), "reason": shownReason(v)})
		}
		if g.Log != nil {
			if err := g.Log.Append(rec); err != nil {
				s.logf("gate: keep the verdict of %s: %v", ref, err)
			}
		}
	}
	return !same
}

// shownReason is the reason a listing gives for v. In this version the gate only records, so a change request it
// would merge is held for gate.Observe.
func shownReason(v gateVerdict) string {
	if v.merge {
		return gate.Observe
	}
	return v.reason
}

// gateOf is what a listing or a detail shows of the gate on the done issue ref: nil for a project the gate does not
// cover.
func (s *Server) gateOf(gj GateJudger, ref string) *inboxapi.Gate {
	g := s.Gate
	if g == nil || gj == nil {
		return nil
	}
	r, err := s.inbox().ParseRef(ref)
	if err != nil {
		return nil
	}
	level := gj.GateLevel(r)
	if level != config.MergeAlways && level != config.MergeAuto {
		return nil
	}
	out := &inboxapi.Gate{Level: string(level), Verdict: inboxapi.GateHold}
	if g.Off != "" {
		out.Reason = gate.Stopped
		if g.Off == inboxapi.GateStoppedShared {
			out.Reason = gate.SharedInbox
		}
		return out
	}
	g.init()
	g.mu.Lock()
	v, ok := g.verdicts[ref]
	g.mu.Unlock()
	if !ok || v.level != level {
		out.Reason = NotJudged
		return out
	}
	out.Reason, out.At = shownReason(v), v.at
	return out
}

// withGate adds the state of the gate and what it decided on each done issue to a listing.
func (s *Server) withGate(out *inboxapi.Inbox) {
	gj := s.gateJudger()
	if gj == nil || !gj.GateCovers() {
		return
	}
	out.GateState = &inboxapi.GateState{Running: s.Gate.Off == "", Stopped: s.Gate.Off}
	for i := range out.Items {
		if out.Items[i].State == inbox.Done {
			out.Items[i].Gate = s.gateOf(gj, out.Items[i].Ref)
		}
	}
}
