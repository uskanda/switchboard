package inboxserve

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/gate"
	"github.com/uskanda/switchboard/internal/gatelog"
	"github.com/uskanda/switchboard/internal/gatestate"
	"github.com/uskanda/switchboard/internal/inbox"
)

// GateRecheck is how long a verdict stands that nothing on the issue itself would change, before the gate looks
// again: a change request retargeted or reopened on the forge leaves the issue as it was.
const GateRecheck = 10 * time.Minute

// GateRetry is how long the gate leaves a verdict that rests on a read the forge did not answer.
const GateRetry = time.Minute

// GateRoundTimeout bounds the judgments of one listing.
const GateRoundTimeout = 2 * time.Minute

// GateBaseWait is how long the gate waits, after it merged, for a CI to show on what the merge put on the base
// branch; with none by then, the next change of the project may be merged.
const GateBaseWait = 10 * time.Minute

// GateResultsFor is how long a listing shows what the gate merged.
const GateResultsFor = 24 * time.Hour

// GateAskFor is how long the gate goes on asking a forge what became of a merge whose answer it did not get.
const GateAskFor = time.Hour

// GateRevertEvery is how often the gate reads a base branch for commits that revert what it merged there.
const GateRevertEvery = 10 * time.Minute

// GateRevertSlack is how long before the oldest merge it follows the gate reads a base branch from: a forge lists
// the commits by the date their committer gave them, and the clock of whoever reverted may be behind.
const GateRevertSlack = time.Hour

// NotJudged is the reason on a done issue the gate has not judged yet: the service just started, or the forge could
// not be read.
const NotJudged = "not_judged"

// GateJudger is what the merge gate needs of the inbox: *inbox.Inbox tells which projects the gate covers and which
// of them only record, judges a done issue, merges its change request, and writes the record of a merge.
type GateJudger interface {
	GateCovers() bool
	GateLevel(ref forge.IssueRef) config.Merge
	GateObserve(ref forge.IssueRef) bool
	GateJudge(ctx context.Context, src inbox.GateSource, ref forge.IssueRef, level config.Merge, stamp string) (*inbox.GateJudgment, error)
	GateMerge(ctx context.Context, src inbox.GateSource, m forge.Merges, ref forge.IssueRef, level config.Merge) (*inbox.GateJudgment, error)
	GateNote(ref forge.IssueRef, j *inbox.GateJudgment, at time.Time) string
}

// GateNotifier is told of each change request the gate merged, with the title of its issue, and of each project
// whose level the gate lowered, with the level in effect before; *push.Notifier is one.
type GateNotifier interface {
	GateMerged(ctx context.Context, r inboxapi.GateResult, title string)
	GateDemoted(ctx context.Context, d inboxapi.GateDemotion, from string)
}

// Gate is the merge gate of the inbox service (ADR-089): it judges the done issues of the projects whose merge is
// always or auto, each time the forges are listed, keeps what it decided, and merges the change requests that meet
// every condition, with the inbox token (Server.Merges). In a project that only records (merge_observe) it merges
// nothing, and a change request it would merge is shown as held for gate.Observe.
//
// It follows what it merged: when the CI of what a merge put on the base branch fails, or a commit on the base
// branch reverts the merge within gatestate.Keep, it lowers the level of the project by one step, always to auto
// and auto to never. The level it goes by is the stricter of the configured one and the lowered one, and only the
// host puts a lowered level back (switchboard inbox gate restore).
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
	// State keeps, in the state directory, that the gate was stopped, what it merged, and the levels it lowered. A
	// gate without it, or one that cannot read it, is stopped: it must not take a state it cannot read for one that
	// lets it merge.
	State *gatestate.Store
	// Records reads, by forge kind, the commit a merge put on the base branch and the commits put there since, and
	// writes the gate's record on the change request, with the inbox token.
	Records map[string]forge.MergeRecords
	// PerDay is how many change requests the gate merges in one project within 24 hours
	// (inbox.merge_gate.max_per_day, read at the start); config.DefaultMergesPerDay when it is not positive.
	PerDay int

	once     sync.Once
	listings chan *inboxapi.Inbox
	reads    *inbox.GateReads

	mu        sync.Mutex
	verdicts  map[string]gateVerdict    // by issue ref
	attempts  map[string]*gateAttempt   // by issue ref: the merges whose answers were lost
	logged    map[string]gatelog.Record // the last record written for each issue
	limited   map[string]time.Time      // forge kind -> when its rate limit ends
	reverts   map[string]time.Time      // project and base branch -> when the branch is read for reverts next
	run       context.Context           // RunGate's, while it runs
	stopWatch context.CancelFunc        // ends the reads the gate keeps going, while a project is covered
	broken    bool                      // a merge or a lowered level could not be kept in State: the gate is stopped until a restart
	said      string                    // the last reason of a stop written to the service's log
}

// gateVerdict is what the gate decided on one issue.
type gateVerdict struct {
	stamp   string // the issue as the listing showed it when it was judged
	sha     string
	cr      int
	level   config.Merge
	merge   bool
	reason  string
	held    string    // why a verdict to merge is not acted on; set on every verdict to merge the gate did not make
	detail  string    // what the forge said, with the reason gate.Refused
	merged  bool      // the gate merged the change request
	unread  bool      // it rests on a read the forge did not answer
	at      time.Time // when the gate first reached this verdict, or merged
	checked time.Time // when it last looked
}

// gateOutcome is what a round made of one issue: the judgment, why a verdict to merge was not acted on, and whether
// the gate merged.
type gateOutcome struct {
	j      *inbox.GateJudgment
	held   string
	merged bool
	kept   bool  // j is the verdict kept from an earlier round: no forge was read for it in this one
	err    error // the judgment before the merge failed; j is then nil
}

// gateAttempt is a merge the gate asked a forge for and got no answer to: the forge may have merged all the same.
// Until the forge says what became of it, the gate does nothing else with the issue and merges nothing in its
// project.
type gateAttempt struct {
	ref     forge.IssueRef
	title   string
	stamp   string
	j       *inbox.GateJudgment
	at      time.Time // when the gate asked for the merge
	checked time.Time // when the forge was last asked what became of it
}

// perDay is the daily cap of merges in one project.
func (g *Gate) perDay() int {
	if g.PerDay > 0 {
		return g.PerDay
	}
	return config.DefaultMergesPerDay
}

// gateState reads what the gate keeps in the state directory, and says why the gate is stopped: the reason of the
// configuration, inboxapi.GateStoppedState for a state it cannot read or could not keep, and GateStoppedManual
// after a stop; "" while it runs.
func (s *Server) gateState() (gatestate.State, string) {
	g := s.Gate
	g.init()
	st, why, problem := gatestate.State{}, g.Off, ""
	if why == "" {
		g.mu.Lock()
		broken := g.broken
		g.mu.Unlock()
		switch {
		case g.State == nil:
			why, problem = inboxapi.GateStoppedState, "it has no state directory"
		case broken:
			why, problem = inboxapi.GateStoppedState, "a merge or a lowered level could not be kept; start the service again once the state directory can be written"
		default:
			var err error
			if st, err = g.State.Read(); err != nil {
				st, why, problem = gatestate.State{}, inboxapi.GateStoppedState, err.Error()
			} else if st.Stopped != nil {
				why = inboxapi.GateStoppedManual
			}
		}
	}
	g.mu.Lock()
	say := problem != "" && g.said != problem
	g.said = problem
	g.mu.Unlock()
	if say {
		s.logf("gate: stopped: %s", problem)
	}
	return st, why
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

// mergeOf is the merge the gate made of the change request of the listed issue it, when st keeps one.
func mergeOf(st gatestate.State, it inboxapi.Item) (gatestate.Merge, bool) {
	if it.ChangeSHA == "" {
		return gatestate.Merge{}, false
	}
	for i := len(st.Merges) - 1; i >= 0; i-- {
		if m := st.Merges[i]; m.Ref == it.Ref && m.SHA == it.ChangeSHA && (it.ChangeNumber == 0 || m.CR == it.ChangeNumber) {
			return m, true
		}
	}
	return gatestate.Merge{}, false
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
		g.attempts = map[string]*gateAttempt{}
		g.logged = map[string]gatelog.Record{}
		g.limited = map[string]time.Time{}
		g.reverts = map[string]time.Time{}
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

// gateRounds is what one round keeps of the projects it went through.
type gateRounds struct {
	pending map[string]bool // project -> the gate still waits on a merge it made there (gateFollow)
	// merged is, by project, that the gate merged there in this round, or does not know yet whether a merge it
	// asked for there went through.
	merged map[string]bool
}

// gateRound judges the done issues of in that are due: those not judged yet, those the listing shows changed, those
// held for a reason that ends by itself, and those not looked at for GateRecheck. It merges the change requests
// that meet every condition, one for each project, and nothing while the gate is stopped. Before it judges, it
// looks at what became of the merges it made (gateFollow), and judges by the levels as they are after that.
func (s *Server) gateRound(ctx context.Context, in *inboxapi.Inbox) {
	g := s.Gate
	gj := s.gateJudger()
	if gj == nil || !gj.GateCovers() {
		return
	}
	g.init()
	rs := &gateRounds{pending: map[string]bool{}, merged: map[string]bool{}}
	ctx, cancel := context.WithTimeout(ctx, GateRoundTimeout)
	defer cancel()
	now := s.now()
	// Before anything else, and also while the gate is stopped: a merge the forge made is kept, whatever came after.
	asked := s.gateAttempts(ctx, gj, rs, now)
	st, stopped := s.gateState()
	if stopped != "" {
		if asked {
			s.listingChanged()
		}
		return
	}
	g.reads.NewRound()
	recheck := g.Recheck
	if recheck <= 0 {
		recheck = GateRecheck
	}
	listed := map[string]bool{}
	whole, changed := len(in.Errors) == 0, asked
	if s.gateFollow(ctx, gj, rs, st, now) {
		// A level was lowered: the round judges by the state as it is now.
		changed = true
		if st, stopped = s.gateState(); stopped != "" {
			s.listingChanged()
			return
		}
	}
	for _, it := range in.Items {
		if it.State != inbox.Done {
			continue
		}
		ref, err := s.inbox().ParseRef(it.Ref)
		if err != nil {
			continue
		}
		configured := gj.GateLevel(ref)
		if configured != config.MergeAlways && configured != config.MergeAuto {
			continue
		}
		stamp := stampOf(it)
		if m, ok := mergeOf(st, it); ok {
			// The gate merged this change request, in this process or in one before it: it stays merged while the
			// issue is listed, whatever became of the project's level, and is not judged again.
			listed[it.Ref] = true
			if s.gateKeepMerged(it.Ref, stamp, m, now) {
				changed = true
			}
			continue
		}
		level := st.LevelOf(gatestate.ProjectOf(it.Ref), configured)
		if level == config.MergeNever {
			continue // the gate lowered the project to never: it judges and merges nothing there
		}
		listed[it.Ref] = true
		if ctx.Err() != nil {
			whole = false
			continue
		}
		g.mu.Lock()
		v, judged := g.verdicts[it.Ref]
		until := g.limited[ref.Kind()]
		_, asking := g.attempts[it.Ref]
		g.mu.Unlock()
		if asking {
			continue // the gate asked for its merge and does not know what became of it
		}
		if now.Before(until) {
			continue // the forge's rate limit is used up: nothing is read until it resets
		}
		src := inbox.GateSource{CI: s.CI[ref.Kind()], Changes: g.Changes[ref.Kind()], Reads: g.reads}
		var out gateOutcome
		switch {
		case !judged || v.due(stamp, level, now, recheck):
			c, cancel := context.WithTimeout(ctx, FetchTimeout)
			out.j, out.err = gj.GateJudge(c, src, ref, level, stamp)
			cancel()
		case v.merge && !v.merged && v.held != gate.Unreadable:
			// A verdict to merge the gate did not act on: what held it may have ended.
			out.j, out.kept = &inbox.GateJudgment{Level: v.level, Merge: true, CR: v.cr, SHA: v.sha}, true
		default:
			continue
		}
		if out.err == nil && out.j.Merge {
			acted := s.gateAct(ctx, gj, rs, it, ref, src, out.j, level, now)
			// Held without a look at the forge, the kept verdict is as old as it was.
			acted.kept = out.kept && acted.j == out.j
			out = acted
		}
		var rl *forge.RateLimitError
		switch err := out.err; {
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
		if s.gateKeep(it.Ref, stamp, out, now) {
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

// gateAct acts on the verdict j to merge the change request of the listed issue it, at level, the level in effect in
// its project: it merges, unless the project only records, the gate was stopped meanwhile, the project is at its
// daily cap, or the gate still waits on a merge it made in the project. Before it merges, the inbox judges the issue
// again from reads made afresh.
func (s *Server) gateAct(ctx context.Context, gj GateJudger, rs *gateRounds, it inboxapi.Item, ref forge.IssueRef, src inbox.GateSource,
	j *inbox.GateJudgment, level config.Merge, now time.Time) gateOutcome {
	g := s.Gate
	if gj.GateObserve(ref) {
		return gateOutcome{j: j, held: gate.Observe}
	}
	// The state is read again for each merge: a stop is taken up within the round.
	st, stopped := s.gateState()
	project := gatestate.ProjectOf(it.Ref)
	switch {
	case stopped != "":
		return gateOutcome{j: j, held: gate.Stopped}
	case st.MergedSince(project, now.Add(-24*time.Hour)) >= g.perDay():
		return gateOutcome{j: j, held: gate.DailyLimit}
	case rs.merged[project] || rs.pending[project]:
		return gateOutcome{j: j, held: gate.BasePending}
	}
	c, cancel := context.WithTimeout(ctx, 2*FetchTimeout)
	defer cancel()
	src.Reads = nil
	mj, err := gj.GateMerge(c, src, s.Merges[ref.Kind()], ref, level)
	landed := ""
	switch {
	case err != nil && mj == nil:
		return gateOutcome{err: err}
	case err != nil:
		// The forge did not answer the merge, and may have merged all the same: it is asked whether it did. The
		// time given to the merge may be what ran out, so the question gets its own.
		s.logf("gate: merge of %s: %v", it.Ref, err)
		a := &gateAttempt{ref: ref, title: it.Title, stamp: stampOf(it), j: mj, at: now, checked: now}
		merged := false
		if landed, merged, _ = s.gateAsk(ctx, it.Ref, a); !merged {
			// Not merged as far as the forge says now, or it did not say: a merge it is still making shows later. The
			// gate asks again before it does anything else with the issue or merges in its project.
			g.mu.Lock()
			g.attempts[it.Ref] = a
			g.mu.Unlock()
			rs.merged[project] = true
			mj.Unread = true
			return gateOutcome{j: mj, held: gate.Unreadable}
		}
		mj.Merged = true
	case !mj.Merged:
		return gateOutcome{j: mj} // held after all: the reads made afresh say so, or the forge refused
	}
	rs.merged[project] = true
	s.gateMerged(ctx, gj, it.Ref, it.Title, ref, mj, landed, now)
	return gateOutcome{j: mj, merged: true}
}

// gateAsk asks the forge what became of the merge a asked for, of the issue named refText: whether the change
// request is merged, with the commit that put on its base branch, and whether the forge said at all.
func (s *Server) gateAsk(ctx context.Context, refText string, a *gateAttempt) (landed string, merged, known bool) {
	rec := s.Gate.Records[a.ref.Kind()]
	if rec == nil {
		return "", false, false
	}
	c, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	landed, err := rec.MergedCommit(c, a.ref.Owner, a.ref.Repo, a.j.CR)
	switch {
	case err == nil:
		return landed, true, true
	case errors.Is(err, forge.ErrNotMerged):
		return "", false, true
	}
	s.logf("gate: what became of the merge of %s: %v", refText, err)
	return "", false, false
}

// gateAttempts asks the forges what became of the merges whose answers were lost, each after GateRetry. One the
// forge made is kept as the gate's merge, with its record and its notification, also when the issue left the
// listing. One it did not make is forgotten, and the issue is judged again. While a forge does not say, for at most
// GateAskFor, the gate merges nothing else in the project. It reports whether a merge was kept.
func (s *Server) gateAttempts(ctx context.Context, gj GateJudger, rs *gateRounds, now time.Time) (kept bool) {
	g := s.Gate
	g.mu.Lock()
	open := make(map[string]gateAttempt, len(g.attempts))
	for ref, a := range g.attempts {
		open[ref] = *a
	}
	g.mu.Unlock()
	for refText, a := range open {
		project := gatestate.ProjectOf(refText)
		if now.Sub(a.checked) < GateRetry {
			rs.merged[project] = true
			continue
		}
		landed, merged, known := s.gateAsk(ctx, refText, &a)
		switch {
		case merged:
			a.j.Merged = true
			s.gateMerged(ctx, gj, refText, a.title, a.ref, a.j, landed, a.at)
			s.gateKeep(refText, a.stamp, gateOutcome{j: a.j, merged: true}, now)
			rs.merged[project], kept = true, true
		case !known && now.Sub(a.at) < GateAskFor:
			g.mu.Lock()
			if p := g.attempts[refText]; p != nil {
				p.checked = now
			}
			g.mu.Unlock()
			rs.merged[project] = true
			continue
		case !known:
			s.logf("gate: the forge did not say within %s what became of the merge of %s: the gate keeps no merge of it", GateAskFor, refText)
		}
		g.mu.Lock()
		delete(g.attempts, refText)
		g.mu.Unlock()
	}
	return kept
}

// gateFollow looks at what became of the merges st keeps, in the projects the gate covers, before a round judges
// anything. Of a merge it still waits on, it reads the CI of what the merge put on the base branch: a check that
// failed lowers the level of the project, and a CI that ended, or none within GateBaseWait, ends the wait; until
// then the round merges nothing else in the project (rs.pending). Of every merge whose base branch it knows, it
// reads that branch every GateRevertEvery for a commit that reverts the merge, which lowers the level too. It
// reports whether the state must be read again: a level was lowered, or could not be kept.
func (s *Server) gateFollow(ctx context.Context, gj GateJudger, rs *gateRounds, st gatestate.State, now time.Time) (lowered bool) {
	g := s.Gate
	var order []string
	branches := map[string]*gateBranch{}
	for _, m := range st.Merges {
		ref, err := s.inbox().ParseRef(m.Ref)
		if err != nil {
			continue // of a project that is configured no more
		}
		configured := gj.GateLevel(ref)
		if configured != config.MergeAlways && configured != config.MergeAuto {
			continue
		}
		project := gatestate.ProjectOf(m.Ref)
		if m.Settled.IsZero() {
			settled, failed := false, false
			if !s.gateLimited(ref.Kind(), now) && ctx.Err() == nil {
				settled, failed = s.gateSettled(ctx, ref, m, now)
			}
			if failed && !m.Failed {
				again, kept := s.gateDemote(ctx, m, configured, gatestate.CauseBaseCI, "")
				lowered = lowered || again
				// A failure the state does not keep must be read once more, by the service that starts next: the
				// merge stays one that is waited on.
				settled = settled && kept
			}
			if settled {
				if err := g.State.Settle(m); err != nil {
					s.logf("gate: %v", err)
					settled = false
				}
			}
			if !settled {
				rs.pending[project] = true
			}
		}
		if m.Base == "" || m.Reverted != "" {
			continue // no branch to read, or the revert of this merge is counted
		}
		key := project + "\x00" + m.Base
		b := branches[key]
		if b == nil {
			b = &gateBranch{ref: ref, project: project, base: m.Base, configured: configured, oldest: m.At}
			branches[key] = b
			order = append(order, key)
		}
		b.merges = append(b.merges, m)
		if m.At.Before(b.oldest) {
			b.oldest = m.At
		}
	}
	for _, key := range order {
		b := branches[key]
		g.mu.Lock()
		next := g.reverts[key]
		g.mu.Unlock()
		if now.Before(next) || s.gateLimited(b.ref.Kind(), now) || ctx.Err() != nil {
			continue
		}
		if s.gateReverts(ctx, key, b, now) {
			lowered = true
		}
	}
	return lowered
}

// gateBranch is a base branch of a project with the merges the gate made on it and still reads it for.
type gateBranch struct {
	ref        forge.IssueRef // an issue of the project
	project    string
	base       string
	configured config.Merge
	merges     []gatestate.Merge
	oldest     time.Time // when the first of merges was made
}

// gateLimited reports whether the rate limit of the forge of kind is used up at now: nothing is read until it resets.
func (s *Server) gateLimited(kind string, now time.Time) bool {
	s.Gate.mu.Lock()
	defer s.Gate.mu.Unlock()
	return now.Before(s.Gate.limited[kind])
}

// The words that say, in the message of a commit on a base branch, what the commit reverts.
var (
	// git revert writes "This reverts commit <hash>." for a commit, "This reverts commit <hash>, reversing changes made
	// to <hash>." for a merge commit, and a shortened hash with --reference (V76). GitHub's revert of a pull request
	// that was merged by squash writes the first of them (V78). The revert of a revert names the revert, so it brings
	// no merge back into question.
	reverted = regexp.MustCompile(`This reverts commit ([0-9A-Za-z]+)`)
	// GitLab's revert of a merge request names the merge request, and no commit (V78).
	revertedMR = regexp.MustCompile(`This reverts merge request !([0-9]+)`)
	// GitHub's revert of a pull request that was merged with a merge commit names nothing in its commit (V78). It is
	// made on a branch revert-<number>-<branch>, which the merge commit of the revert names.
	revertedPR = regexp.MustCompile(`(?m)^Merge pull request #[0-9]+ from [^\s/]+/revert-([0-9]+)-`)
)

// gateShortHash is the least length of a shortened hash that is taken for the commit it starts: the shortest git writes.
const gateShortHash = 7

// revertsMerge reports whether message, of a commit on the base branch of a project on the forge of kind, says that
// the commit reverts the merge m: by the commit the merge put on the base branch, by the commit of the change request
// that was merged, or by the number of the change request in the words of that forge. A word that is not written by
// git or by the forge, as a person may write one, is not counted.
func revertsMerge(kind, message string, m gatestate.Merge) bool {
	for _, named := range reverted.FindAllStringSubmatch(message, -1) {
		for _, sha := range []string{m.Landed, m.SHA} {
			if sha != "" && (named[1] == sha || shortFor(named[1], sha)) {
				return true
			}
		}
	}
	var numbered *regexp.Regexp
	switch kind {
	case forge.GitHub:
		numbered = revertedPR
	case forge.GitLab:
		numbered = revertedMR
	default:
		return false
	}
	for _, named := range numbered.FindAllStringSubmatch(message, -1) {
		if n, err := strconv.Atoi(named[1]); err == nil && n == m.CR {
			return true
		}
	}
	return false
}

// shortFor reports whether short is a shortened form of the commit hash sha.
func shortFor(short, sha string) bool {
	if len(short) < gateShortHash || len(short) >= len(sha) {
		return false
	}
	for _, r := range short {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return strings.EqualFold(sha[:len(short)], short)
}

// gateReverts reads the base branch b for commits that revert a merge the gate made on it, and lowers the level of
// the project for each merge so reverted, once. The branch is read from GateRevertSlack before the oldest merge
// each time, not from the last read: a revert committed earlier and pushed later is dated before that read. A
// branch that could not be read is read again after GateRetry. It reports as gateFollow does.
func (s *Server) gateReverts(ctx context.Context, key string, b *gateBranch, now time.Time) (lowered bool) {
	g := s.Gate
	rec := g.Records[b.ref.Kind()]
	if rec == nil {
		return false
	}
	c, cancel := context.WithTimeout(ctx, FetchTimeout)
	commits, more, err := rec.CommitsSince(c, b.ref.Owner, b.ref.Repo, b.base, b.oldest.Add(-GateRevertSlack))
	cancel()
	wait := GateRevertEvery
	var rl *forge.RateLimitError
	switch {
	case errors.As(err, &rl):
		g.mu.Lock()
		g.limited[b.ref.Kind()] = rl.Reset
		g.mu.Unlock()
		wait = GateRetry
	case err != nil:
		s.logf("gate: the commits of %s in %s: %v", b.base, b.project, err)
		wait = GateRetry
	case more:
		s.logf("gate: %s of %s holds more commits since the gate merged there than it reads: a revert among the older ones is not seen", b.base, b.project)
	}
	g.mu.Lock()
	g.reverts[key] = now.Add(wait)
	g.mu.Unlock()
	// The oldest commit first: of two that revert one merge, the first is the one kept.
	for _, commit := range slices.Backward(commits) {
		for i := range b.merges {
			m := &b.merges[i]
			if m.Reverted != "" || !revertsMerge(b.ref.Kind(), commit.Message, *m) {
				continue
			}
			m.Reverted = commit.SHA
			if again, _ := s.gateDemote(ctx, *m, b.configured, gatestate.CauseRevert, commit.SHA); again {
				lowered = true
			}
		}
	}
	return lowered
}

// gateDemote lowers the level of the project of the merge m, whose merge is configured, by one step for cause: the
// CI of what m put on the base branch failed, or the commit by reverted m. The state directory keeps the level and
// that m was counted; the audit log and the devices are told once, when a level was lowered. A project that is at
// never already is lowered no further. It reports whether the state must be read again (again): the level was
// lowered, or could not be kept, and the gate is then stopped, since it must not go on at the level it meant to
// leave. kept is whether the state directory keeps that m was counted for cause.
func (s *Server) gateDemote(ctx context.Context, m gatestate.Merge, configured config.Merge, cause, by string) (again, kept bool) {
	g := s.Gate
	project := gatestate.ProjectOf(m.Ref)
	d, err := g.State.Demote(m, configured, cause, by)
	if err != nil {
		s.logf("gate: lower the level of %s: %v", project, err)
		g.mu.Lock()
		g.broken = true
		g.mu.Unlock()
		return true, false
	}
	if d == nil {
		return false, true
	}
	s.logf("gate: the level of %s is lowered from %s to %s: %s after the merge of %s", project, d.From, d.Level, cause, m.Ref)
	if s.Audit != nil {
		// The project, the levels, the cause and the merge it came from, and nothing a person or a forge wrote.
		fields := map[string]any{"project": project, "from": d.From, "to": d.Level, "cause": cause, "issue": m.Ref, "cr": m.CR}
		if by != "" {
			fields["commit"] = by
		}
		s.Audit.Log("gate.demoted", fields)
	}
	if s.GateNotify != nil {
		c, cancel := context.WithTimeout(ctx, FetchTimeout)
		defer cancel()
		s.GateNotify.GateDemoted(c, inboxapi.GateDemotion{Ref: project, Configured: string(configured), Level: d.Level, Cause: cause,
			Issue: m.Ref, Number: m.CR, At: d.At}, d.From)
	}
	return true, true
}

// gateSettled reads the CI of what the merge m put on the base branch: whether it has ended, and whether a check of
// it failed. A job that waits for a person counts as ended: the checks that run by themselves are over. Without a
// commit or a CI to read, and while the commit shows no check, the merge is waited on for GateBaseWait. A check
// failed as it does for the base branch of a change (gate.BaseRed): a cancelled one did not.
func (s *Server) gateSettled(ctx context.Context, ref forge.IssueRef, m gatestate.Merge, now time.Time) (settled, failed bool) {
	waited := now.Sub(m.At) >= GateBaseWait
	ci := s.CI[ref.Kind()]
	if m.Landed == "" || ci == nil {
		return waited, false
	}
	if m.Landed == m.SHA && !waited {
		// A merge by fast-forward: the commit on the base branch is the change request's own, and the checks it
		// shows at first are those the change request passed. The base branch's own are given time to show.
		return false, false
	}
	c, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	checks, err := ci.CommitChecks(c, ref.Owner, ref.Repo, m.Landed)
	var rl *forge.RateLimitError
	switch {
	case errors.As(err, &rl):
		s.Gate.mu.Lock()
		s.Gate.limited[ref.Kind()] = rl.Reset
		s.Gate.mu.Unlock()
		return false, false
	case err != nil:
		s.logf("gate: the checks of %s on %s: %v", m.Landed, gatestate.ProjectOf(m.Ref), err)
		return false, false
	case len(checks) == 0:
		return waited, false
	}
	settled = true
	for _, ch := range checks {
		settled = settled && ch.Done
		failed = failed || ch.Failed()
	}
	return settled, failed
}

// gateMerged does what follows a merge the gate made at at of the change request of the issue named refText, titled
// title: it keeps the merge in the state directory, adds the commit the merge put on the base branch (landed, or as
// the forge names it), writes the record on the change request, and tells the devices. None of them undoes the merge
// when it fails.
func (s *Server) gateMerged(ctx context.Context, gj GateJudger, refText, title string, ref forge.IssueRef, j *inbox.GateJudgment, landed string, at time.Time) {
	g := s.Gate
	rec := g.Records[ref.Kind()]
	c, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	// The merge is kept before anything more is read: a service that ends here still counts it and waits for it.
	m := gatestate.Merge{Ref: refText, CR: j.CR, SHA: j.SHA, Landed: landed, Base: j.Base, Level: string(j.Level), At: at}
	kept := true
	if err := g.State.AddMerge(m); err != nil {
		// Without it the gate can neither count this merge nor wait for it: it merges nothing more.
		s.logf("gate: keep the merge of %s: %v", refText, err)
		g.mu.Lock()
		g.broken = true
		g.mu.Unlock()
		kept = false
	}
	if landed == "" && rec != nil {
		var err error
		if landed, err = rec.MergedCommit(c, ref.Owner, ref.Repo, j.CR); err != nil {
			s.logf("gate: the commit the merge of %s put on %s: %v", refText, j.Base, err)
		}
	}
	if ci := s.CI[ref.Kind()]; landed == "" && ci != nil && j.Base != "" {
		// The forge names no commit: the head of the base branch stands in. A later commit's CI covers the merge too,
		// and a check of it that failed lowers the level as one of the merge's own commit would: the base branch broke
		// after the merge either way, and the gate falls to the stricter side.
		var err error
		if landed, err = ci.BranchHead(c, ref.Owner, ref.Repo, j.Base); err != nil {
			s.logf("gate: the head of %s after the merge of %s: %v", j.Base, refText, err)
		}
	}
	if kept && landed != m.Landed {
		// Without the commit, the merge is waited on for GateBaseWait.
		if err := g.State.SetLanded(m, landed); err != nil {
			s.logf("gate: keep the commit the merge of %s put on %s: %v", refText, j.Base, err)
		}
	}
	var err error = forge.ErrNotFound
	if rec != nil {
		err = rec.NoteChangeRequest(c, ref.Owner, ref.Repo, j.CR, gj.GateNote(ref, j, at))
	}
	if err != nil {
		s.logf("gate: the record on the change request of %s: %v", refText, err)
		if s.Audit != nil {
			s.Audit.Log("gate.comment_failed", map[string]any{"issue": refText, "cr": j.CR, "sha": j.SHA, "level": string(j.Level)})
		}
	}
	if s.GateNotify != nil {
		s.GateNotify.GateMerged(c, inboxapi.GateResult{Ref: refText, Number: j.CR, SHA: j.SHA, Level: string(j.Level), At: at}, title)
	}
}

// gateKeepMerged keeps, for the issue ref, that the gate merged its change request as m says. It reports whether
// what a listing shows of the issue changed.
func (s *Server) gateKeepMerged(ref, stamp string, m gatestate.Merge, now time.Time) bool {
	g := s.Gate
	g.mu.Lock()
	defer g.mu.Unlock()
	old, had := g.verdicts[ref]
	g.verdicts[ref] = gateVerdict{stamp: stamp, sha: m.SHA, cr: m.CR, level: config.Merge(m.Level), merge: true, merged: true, at: m.At, checked: now}
	return !had || !old.merged || old.sha != m.SHA
}

// gateKeep keeps what a round made of the issue ref, and writes it to the audit log and to the gate's log when it
// differs from the last one written for the issue. It reports whether what a listing shows of the issue changed.
func (s *Server) gateKeep(ref, stamp string, out gateOutcome, now time.Time) bool {
	g, j := s.Gate, out.j
	v := gateVerdict{stamp: stamp, sha: j.SHA, cr: j.CR, level: j.Level, merge: j.Merge, reason: j.Reason, held: out.held, detail: j.Detail,
		merged: out.merged, unread: j.Unread, at: now, checked: now}
	rec := gatelog.Record{At: now, Ref: ref, CR: j.CR, SHA: j.SHA, Level: string(j.Level), Verdict: gatelog.Hold, Reason: shownReason(v)}
	if out.merged || out.held == gate.Observe {
		// The gate merged, or would in a project that does not only record.
		rec.Verdict, rec.Reason, rec.Merged = gatelog.Merge, "", out.merged
	}
	g.mu.Lock()
	old, had := g.verdicts[ref]
	same := had && old.sha == v.sha && old.cr == v.cr && old.level == v.level && old.merge == v.merge && old.reason == v.reason &&
		old.held == v.held && old.detail == v.detail && old.merged == v.merged
	if same {
		v.at = old.at
	}
	if out.kept && had {
		// No forge was read for it: it is due again as if this round had not been.
		v.checked = old.checked
	}
	g.verdicts[ref] = v
	last, wrote := g.logged[ref]
	write := !wrote || last.CR != rec.CR || last.SHA != rec.SHA || last.Level != rec.Level || last.Verdict != rec.Verdict ||
		last.Reason != rec.Reason || last.Merged != rec.Merged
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
			// The issue, the change request, the commit, the level and the reason, and nothing a person, a run or a
			// forge wrote.
			fields := map[string]any{"issue": ref, "cr": j.CR, "sha": j.SHA, "level": string(j.Level)}
			event := "gate.merged"
			if !out.merged {
				event, fields["reason"] = "gate.hold", shownReason(v)
			}
			s.Audit.Log(event, fields)
		}
		if g.Log != nil {
			if err := g.Log.Append(rec); err != nil {
				s.logf("gate: keep the verdict of %s: %v", ref, err)
			}
		}
	}
	return !same
}

// shownReason is the reason a listing gives for v: why the gate holds the change request, or why it does not act on
// a verdict to merge it. It is empty for a change request the gate merged.
func shownReason(v gateVerdict) string {
	switch {
	case v.merged:
		return ""
	case v.merge && v.held != "":
		return v.held
	case v.merge:
		return NotJudged
	}
	return v.reason
}

// gateOf is what a listing or a detail shows of the gate on the done issue ref, with the state st: nil for a project
// the gate does not cover, and for one it lowered to never, unless it merged the issue's change request before.
func (s *Server) gateOf(gj GateJudger, st gatestate.State, stopped, ref string) *inboxapi.Gate {
	g := s.Gate
	if g == nil || gj == nil {
		return nil
	}
	r, err := s.inbox().ParseRef(ref)
	if err != nil {
		return nil
	}
	configured := gj.GateLevel(r)
	if configured != config.MergeAlways && configured != config.MergeAuto {
		return nil
	}
	g.init()
	g.mu.Lock()
	v, ok := g.verdicts[ref]
	g.mu.Unlock()
	if ok && v.merged {
		// It stays merged whatever became of the gate or of the project's level since.
		return &inboxapi.Gate{Level: string(v.level), Verdict: inboxapi.GateMerge, At: v.at}
	}
	level := st.LevelOf(gatestate.ProjectOf(ref), configured)
	if level == config.MergeNever {
		return nil
	}
	out := &inboxapi.Gate{Level: string(level), Verdict: inboxapi.GateHold}
	switch {
	case stopped == inboxapi.GateStoppedShared:
		out.Reason = gate.SharedInbox
	case stopped != "":
		out.Reason = gate.Stopped
	case !ok || v.level != level:
		out.Reason = NotJudged
	default:
		out.Reason, out.Detail, out.At = shownReason(v), v.detail, v.at
	}
	return out
}

// withGate adds the state of the gate, the projects whose level it lowered, what it decided on each done issue, and
// what it merged within GateResultsFor to a listing.
func (s *Server) withGate(out *inboxapi.Inbox) {
	gj := s.gateJudger()
	if gj == nil || !gj.GateCovers() {
		return
	}
	st, stopped := s.gateState()
	out.GateState = &inboxapi.GateState{Running: stopped == "", Stopped: stopped, Demoted: s.gateDemoted(gj, st)}
	for i := range out.Items {
		if out.Items[i].State == inbox.Done {
			out.Items[i].Gate = s.gateOf(gj, st, stopped, out.Items[i].Ref)
		}
	}
	now := s.now()
	for _, m := range st.Merges {
		if now.Sub(m.At) < GateResultsFor {
			out.GateResults = append(out.GateResults, inboxapi.GateResult{Ref: m.Ref, Number: m.CR, SHA: m.SHA, Level: m.Level, At: m.At})
		}
	}
}

// gateDemoted lists the projects whose level the gate lowered below their configured merge, in the order of their
// names. A lowered level that does not lower the configured merge, and one of a project that is configured no more,
// is kept and not shown: it is in effect again once the configuration is wider than it.
func (s *Server) gateDemoted(gj GateJudger, st gatestate.State) []inboxapi.GateDemotion {
	var out []inboxapi.GateDemotion
	for _, project := range slices.Sorted(maps.Keys(st.Demoted)) {
		ref, err := s.inbox().ParseRef(project + "#1")
		if err != nil {
			continue
		}
		configured := gj.GateLevel(ref)
		level := st.LevelOf(project, configured)
		if (configured != config.MergeAlways && configured != config.MergeAuto) || level == configured {
			continue
		}
		d := st.Demoted[project]
		out = append(out, inboxapi.GateDemotion{Ref: project, Configured: string(configured), Level: string(level), Cause: d.Cause,
			Issue: d.Ref, Number: d.CR, At: d.At})
	}
	return out
}

// gateStop serves POST /v1/gate/stop: the gate merges and judges nothing from now on, in any project, until it is
// resumed on the host (switchboard inbox gate resume). The API has no way back. Stopping a gate that is stopped is
// no error.
func (s *Server) gateStop(w http.ResponseWriter, r *http.Request) {
	if !s.adminOnly(w, r) {
		return
	}
	ran, err := s.Gate.State.Stop()
	if err != nil {
		s.logf("gate: stop: %v", err)
		fail(w, http.StatusInternalServerError, inboxapi.CodeInvalid, "the stop could not be kept in the state directory")
		return
	}
	if ran {
		if s.Audit != nil {
			s.Audit.Log("gate.stopped", map[string]any{"by": "api"})
		}
		s.act(r.Context(), "gate.stop", "")
	}
	s.listingChanged()
	w.WriteHeader(http.StatusNoContent)
}
