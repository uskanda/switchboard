package agent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/prompt"
	"github.com/uskanda/switchboard/internal/trust"
	"github.com/uskanda/switchboard/internal/workspace"
)

// watch is a done issue the agent watches: the commit pushed, its change request, and when it was pushed. It watches
// the CI of the commit first, and then, until the change request closes, whether the change request conflicts with
// its base.
type watch struct {
	project config.Project
	sha     string
	cr      int
	pushed  time.Time
	// conflictsOnly is set once the CI of the commit is over: the change request alone is read, every
	// reconcile_interval, last at checked.
	conflictsOnly bool
	checked       time.Time
	// giveUp is the wait written when the CI failed past the fix limit, kept until it is written back, so that a
	// retry posts it once.
	giveUp *outcome
	// fixWaiting is the cause (prompt.FixConflict or prompt.FixCI) of a fix run that found no free slot, or "";
	// fixSince is when it began to wait. startFixes starts such a fix run before the queue (ADR-054).
	fixWaiting string
	fixSince   time.Time
	// baseWait is set while the change request waits for its red base (ADR-075): the CI of sha failed as the base's
	// did, or the change request conflicts with the red base. Only the change request and the base are read then,
	// every poll_interval. baseNoted is set once the note of the wait is posted, or found after the done post.
	baseWait  bool
	baseNoted bool
	// baseDone is the done of the base merged into the branch, kept until it is posted, so that a retry posts it.
	baseDone *outcome
	// adoptFrom is the commit of the agent's latest done post while sha is a commit pushed to the change request from
	// outside switchboard (ADR-078). Once the CI stage of sha ends without a failure, the agent posts a done naming
	// sha, kept in adoptDone until it is posted, so that the inbox merges sha. A failure or a conflict before that ends
	// the watch, as a person's push did before.
	adoptFrom string
	adoptDone *outcome
	// outside is set when the done of sha is that of a commit pushed from outside switchboard (origin=outside): such
	// a commit is not reviewed (ADR-089).
	outside bool
	// review is set from the end of the CI stage of a commit to review until its review is settled (ADR-089): the
	// review run waits for a slot, goes on, or left a note to act on. reviewSince is when it began. reviewNote is the
	// note of a review run that ended, with its marker, kept until it is posted, so that a failed post costs no
	// second run.
	review      bool
	reviewSince time.Time
	reviewNote  string
}

const (
	ciAppearWithin = 10 * time.Minute // a commit without any CI by then belongs to a repository without CI
	ciWatchFor     = 6 * time.Hour    // the CI of a commit is given up on after this
	ciLogJobs      = 3                // the failed jobs whose logs a fix run gets
)

func (a *Agent) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// startWatch watches the commit sha pushed to change request cr of ref at pushed: its CI while the CI may still
// run, and then whether the change request conflicts with its base.
func (a *Agent) startWatch(p config.Project, ref forge.IssueRef, sha string, cr int, pushed time.Time) {
	if _, ok := a.forgeOf(ref).(forge.CI); !ok {
		return
	}
	late := a.now().Sub(pushed) >= ciWatchFor
	a.mu.Lock()
	a.watches[ref] = &watch{project: p, sha: sha, cr: cr, pushed: pushed, conflictsOnly: late}
	delete(a.unwatched, ref)
	a.mu.Unlock()
	if late {
		a.logf("%s: watching %s for conflicts with the base", ref, sha)
		return
	}
	a.logf("%s: watching the CI of %s", ref, sha)
	a.retune() // the CI is read every poll_interval, also while the relay is up
}

// unwatch stops watching ref, for why.
func (a *Agent) unwatch(ref forge.IssueRef, why string) {
	a.mu.Lock()
	_, ok := a.watches[ref]
	delete(a.watches, ref)
	a.mu.Unlock()
	if !ok {
		return
	}
	a.logf("%s: stopped watching the change request: %s", ref, why)
	a.Audit.Log("ci.watch.ended", map[string]any{"issue": ref.String(), "reason": why})
}

// ciOver ends the CI stage of the watch of ref, for why: the change request is still watched for conflicts. A commit
// pushed from outside switchboard gets its done post then (ADR-078). passed says that the CI of the commit ended
// without a failure, or that the repository has none: then the agent's own commit is reviewed, in a project the gate
// may merge (ADR-089). A CI that did not end in time is not passed.
func (a *Agent) ciOver(ctx context.Context, ref forge.IssueRef, w *watch, why string, passed bool) {
	a.mu.Lock()
	w.conflictsOnly = true
	w.checked = a.now()
	a.mu.Unlock()
	a.logf("%s: stopped watching the CI: %s; still watching for conflicts with the base", ref, why)
	a.Audit.Log("ci.watch.ended", map[string]any{"issue": ref.String(), "reason": why})
	if w.adoptFrom != "" && w.adoptDone == nil {
		a.adoptOver(ctx, ref, w)
	}
	if passed {
		a.reviewAfterCI(ctx, ref, w)
	}
}

// watching reports whether the CI of some issue is watched, or its review is not settled yet. A watch for conflicts
// alone does not count: it is read every reconcile_interval.
func (a *Agent) watching() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, w := range a.watches {
		if !w.conflictsOnly || w.baseWait || w.review {
			return true
		}
	}
	return false
}

// scanWatches finds the done issues of this host's projects to watch: the latest post of the agent is a done post
// naming a commit and a change request. An issue found with nothing to watch is read again only when it changes.
func (a *Agent) scanWatches(ctx context.Context) {
	a.mu.Lock()
	a.scanned = a.now()
	a.mu.Unlock()
	for _, p := range a.projectList() {
		f := a.routeOf(p).Forge
		if _, ok := f.(forge.CI); !ok || a.limited(projectRef(p)) {
			continue
		}
		list, err := f.SearchOpenIssuesWithLabel(ctx, forge.Projects(p.FullName()), a.Config.Labels.Done)
		if a.noteLimit(projectRef(p), err) {
			continue
		}
		if err != nil {
			a.logf("%s: search the done issues: %v", p.Ref, err)
			continue
		}
		for _, s := range list {
			a.mu.Lock()
			_, watched := a.watches[s.Ref]
			at, seen := a.unwatched[s.Ref]
			a.mu.Unlock()
			if !inProject(s.Ref, p) || watched || seen && !s.UpdatedAt.After(at) {
				continue
			}
			if a.limited(s.Ref) {
				break
			}
			a.findWatch(ctx, p, s)
		}
	}
}

func (a *Agent) findWatch(ctx context.Context, p config.Project, s forge.IssueSummary) {
	_, comments, err := a.forgeOf(s.Ref).Thread(ctx, s.Ref)
	if a.noteLimit(s.Ref, err) {
		return
	}
	if err != nil {
		a.logf("%s: read the issue for its CI: %v", s.Ref, err)
		return
	}
	agentID := a.judgeOf(s.Ref).AgentIDOf(s.Ref)
	var last *marker.Marker
	noted := false
	for i := len(comments) - 1; i >= 0 && last == nil; i-- {
		m, ok := marker.Parse(comments[i].Body)
		switch {
		case !ok || comments[i].Author.ID != agentID:
		case m.State == marker.Note && m.Reason == marker.Base:
			noted = true
		case !m.Transient():
			last = m
		}
	}
	if last != nil && last.State == marker.Done && last.SHA != "" && last.CR != 0 {
		a.startWatch(p, s.Ref, last.SHA, last.CR, last.At)
		a.mu.Lock()
		if w := a.watches[s.Ref]; w != nil {
			w.baseNoted = noted
			w.outside = last.Origin == marker.OriginOutside
		}
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	a.unwatched[s.Ref] = s.UpdatedAt
	a.mu.Unlock()
}

// checkWatches reads every watched issue that does not run, and acts on what it finds. The done issues
// are searched again once every reconcile_interval. Call it with pollMu held.
func (a *Agent) checkWatches(ctx context.Context) {
	a.mu.Lock()
	scan := a.now().Sub(a.scanned) >= a.Config.Agent.ReconcileInterval
	a.cycle++ // the bases are read again in this cycle
	a.mu.Unlock()
	if scan {
		a.scanWatches(ctx)
	}
	a.mu.Lock()
	refs := make([]forge.IssueRef, 0, len(a.watches))
	for ref := range a.watches {
		if a.active[ref] == nil && a.reviews[ref] == nil { // the end of a review run reads its issue itself
			refs = append(refs, ref)
		}
	}
	a.mu.Unlock()
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	for _, ref := range refs {
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		w := a.watches[ref]
		a.mu.Unlock()
		if w != nil && !a.limited(ref) {
			a.checkWatch(ctx, ref, w, false)
		}
	}
}

// fixWait is a watch whose fix run waits for a slot, as startFixes orders them.
type fixWait struct {
	ref      forge.IssueRef
	conflict bool
	since    time.Time
}

// startFixes starts the fix runs that wait for a slot, before the queue is offered the slots (ADR-054): the
// conflicts first, then the failed CIs, each by the time it began to wait, then by ref. Each is read again before it
// starts, at once, also in the conflict stage before reconcile_interval. It stops when the agent is at
// agent.max_parallel; a fix run whose project is at its limit keeps waiting and does not hold up the others. Call it
// with pollMu held.
func (a *Agent) startFixes(ctx context.Context) {
	a.mu.Lock()
	var waits []fixWait
	for ref, w := range a.watches {
		if w.fixWaiting != "" && a.active[ref] == nil && a.reviews[ref] == nil {
			waits = append(waits, fixWait{ref: ref, conflict: w.fixWaiting == prompt.FixConflict, since: w.fixSince})
		}
	}
	a.mu.Unlock()
	sort.Slice(waits, func(i, j int) bool {
		wi, wj := waits[i], waits[j]
		if wi.conflict != wj.conflict {
			return wi.conflict
		}
		if !wi.since.Equal(wj.since) {
			return wi.since.Before(wj.since)
		}
		return wi.ref.String() < wj.ref.String()
	})
	for _, fw := range waits {
		if ctx.Err() != nil {
			return
		}
		limit := a.projectLimit(fw.ref)
		a.mu.Lock()
		full := a.slotsTaken() >= a.maxParallel
		slot, _, _ := a.hasSlot(fw.ref, limit)
		w := a.watches[fw.ref]
		still := w != nil && w.fixWaiting != "" && a.active[fw.ref] == nil && a.reviews[fw.ref] == nil
		a.mu.Unlock()
		if full {
			return
		}
		if slot && still && !a.limited(fw.ref) {
			a.checkWatch(ctx, fw.ref, w, true)
		}
	}
}

// waitFix records that the fix run of w for cause found no free slot, and logs it when it begins to wait or its
// cause changes. No queued comment is posted: a done issue never enters the queue.
func (a *Agent) waitFix(ref forge.IssueRef, w *watch, cause string) {
	a.mu.Lock()
	changed := w.fixWaiting != cause
	w.fixWaiting = cause
	if w.fixSince.IsZero() {
		w.fixSince = a.now()
	}
	a.mu.Unlock()
	if changed {
		a.logf("%s: the fix run (%s) waits for a slot", ref, cause)
	}
}

// endWait forgets the waiting fix run of w when it is for cause, or for any cause when cause is "".
func (a *Agent) endWait(w *watch, cause string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if w.fixWaiting != "" && (cause == "" || w.fixWaiting == cause) {
		w.fixWaiting, w.fixSince = "", time.Time{}
	}
}

// checkWatch reads the watched change request of ref and acts on what it finds. force reads it in the conflict
// stage also before reconcile_interval, for a fix run that waits for a slot.
func (a *Agent) checkWatch(ctx context.Context, ref forge.IssueRef, w *watch, force bool) {
	ci, ok := a.forgeOf(ref).(forge.CI)
	if !ok {
		a.unwatch(ref, "the forge client cannot read CI")
		return
	}
	if w.giveUp != nil {
		a.writeGiveUp(ctx, ref, w)
		return
	}
	if w.baseDone != nil {
		a.writeBaseDone(ctx, ref, w)
		return
	}
	if w.adoptDone != nil {
		a.writeAdoptDone(ctx, ref, w)
		return
	}
	if w.conflictsOnly && !w.baseWait {
		if !force && a.now().Sub(w.checked) < a.Config.Agent.ReconcileInterval {
			return
		}
		a.mu.Lock()
		w.checked = a.now()
		a.mu.Unlock()
	}
	st, err := ci.ChangeRequestHead(ctx, ref.Owner, ref.Repo, w.cr)
	if err != nil {
		a.ciError(ref, w, err)
		return
	}
	switch {
	case st.State != forge.CROpen:
		a.unwatch(ref, "the change request was "+st.State)
		return
	case st.Head != w.sha:
		a.adopt(ref, w, st.Head)
		return
	case st.Conflict && w.adoptFrom != "":
		a.unwatch(ref, "the commit pushed from outside switchboard conflicts with the base")
		return
	case st.Conflict:
		// A conflicting change request gets no CI on GitHub, and the CI it had is moot once the base is merged.
		if !a.baseHolds(ctx, ref, w, ci, nil) {
			a.conflicted(ctx, ref, w)
		}
		return
	case w.baseWait:
		a.checkBaseWait(ctx, ref, w, ci)
		return
	}
	a.endWait(w, prompt.FixConflict)
	if w.conflictsOnly {
		a.endWait(w, "")
		return
	}
	checks, err := ci.CommitChecks(ctx, ref.Owner, ref.Repo, w.sha)
	if err != nil {
		a.ciError(ref, w, err)
		return
	}
	var failed []forge.Check
	running := false
	for _, c := range checks {
		if !c.Done {
			running = true
			break
		}
		if c.Failed() {
			failed = append(failed, c)
		}
	}
	age := a.now().Sub(w.pushed)
	switch {
	case len(checks) == 0:
		a.endWait(w, "")
		if age >= ciAppearWithin {
			a.ciOver(ctx, ref, w, "no CI ran on the commit", true)
		}
	case running:
		a.endWait(w, "")
		if age >= ciWatchFor {
			a.ciOver(ctx, ref, w, fmt.Sprintf("the CI did not finish within %s", ciWatchFor), false)
		}
	case len(failed) == 0:
		a.endWait(w, "")
		a.ciOver(ctx, ref, w, "the CI passed", true)
	case w.adoptFrom != "":
		a.unwatch(ref, "the CI of the commit pushed from outside switchboard failed")
	default:
		if !a.baseHolds(ctx, ref, w, ci, failed) {
			a.ciFailed(ctx, ref, w, ci, failed)
		}
	}
}

// adopt watches head, a commit pushed to the change request of w from outside switchboard, in place of the commit of
// w (ADR-078): its CI first, and once that ends without a failure, a done post naming head. Until then the agent's
// latest done post still names the commit before it, from which the inbox merges.
func (a *Agent) adopt(ref forge.IssueRef, w *watch, head string) {
	from := w.adoptFrom
	if from == "" {
		from = w.sha
	}
	a.logf("%s: the change request moved on from %s to %s outside switchboard; watching its CI to post a done for it", ref, w.sha, head)
	a.Audit.Log("ci.watch.adopted", map[string]any{"issue": ref.String(), "from": w.sha, "sha": head})
	a.startWatch(w.project, ref, head, w.cr, a.now())
	a.mu.Lock()
	if nw := a.watches[ref]; nw != nil {
		nw.adoptFrom = from
	}
	a.mu.Unlock()
}

// adoptOver posts the done of the commit of w, pushed from outside switchboard, whose CI stage ended without a
// failure (ADR-078). The done fixes nothing (no fix=), so a merge the inbox waits to make after a conflict fix
// (ADR-048) does not take a commit the agent did not make.
func (a *Agent) adoptOver(ctx context.Context, ref forge.IssueRef, w *watch) {
	o := &outcome{Run: newID(), State: marker.Done, SHA: w.sha, CR: w.cr, Origin: marker.OriginOutside, msg: a.msg}
	o.set(marker.Done, "", a.msg.doneTitle, fmt.Sprintf(a.msg.adopted, shortCommit(w.adoptFrom), shortCommit(w.sha)), a.changeLine(ctx, ref, w))
	a.mu.Lock()
	w.adoptDone = o
	a.mu.Unlock()
	a.writeAdoptDone(ctx, ref, w)
}

// writeAdoptDone posts the done of a commit pushed from outside switchboard, kept on w until it is posted; the watch
// goes on for conflicts with the base, now as the watch of the agent's own done.
func (a *Agent) writeAdoptDone(ctx context.Context, ref forge.IssueRef, w *watch) {
	o := w.adoptDone
	if err := a.writeOut(ctx, ref, o, false); err != nil {
		a.logf("%s: write back the done of the commit pushed from outside switchboard: %v; tried again at the next poll", ref, err)
		return
	}
	a.mu.Lock()
	w.adoptFrom, w.adoptDone, w.outside = "", nil, true
	a.mu.Unlock()
	a.logf("%s: posted a done for %s, pushed from outside switchboard", ref, o.SHA)
	a.Audit.Log("ci.adopted", map[string]any{"issue": ref.String(), "sha": o.SHA, "run": o.Run})
}

// shortCommit is the first 7 characters of a commit, as the comments name it.
func shortCommit(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// ciError handles a failed read of the CI: a token that may not read it ends the watch, logged once per project;
// a change request that is gone ends it too; anything else is tried again at the next poll.
func (a *Agent) ciError(ref forge.IssueRef, w *watch, err error) {
	switch {
	case a.noteLimit(ref, err):
		// A rate limit also answers 403; the watch goes on after the reset.
	case errors.Is(err, forge.ErrForbidden):
		a.unwatch(ref, "the token may not read the CI")
		a.Audit.Log("ci.forbidden", map[string]any{"issue": ref.String(), "error": err.Error()})
		a.mu.Lock()
		logged := a.forbidden[w.project.Ref]
		a.forbidden[w.project.Ref] = true
		a.mu.Unlock()
		if !logged {
			a.logf("%s: the agent's token may not read the CI (%v); give it Actions: Read and Commit statuses: Read on GitHub", w.project.Ref, err)
		}
	case errors.Is(err, forge.ErrNotFound):
		a.unwatch(ref, "the change request is gone")
	default:
		a.logf("%s: read the CI: %v; tried again at the next poll", ref, err)
	}
}

// ciFailed starts a fix run of the failed CI, or, past the fix limit, makes the issue wait (reason ci). A fix run
// that finds no free slot waits for one: startFixes starts it as soon as a slot frees, before the queue (ADR-054).
func (a *Agent) ciFailed(ctx context.Context, ref forge.IssueRef, w *watch, ci forge.CI, failed []forge.Check) {
	fix := &fixInfo{cause: prompt.FixCI, checks: checkNames(failed)}
	pl, err := a.fixPlan(ctx, w.project, ref, a.Config.Labels.Done, fix)
	switch {
	case err != nil:
		a.logf("%s: read the issue for its failed CI: %v; tried again at the next poll", ref, err)
		return
	case pl == nil:
		a.unwatch(ref, "the issue no longer allows a fix run")
		return
	}
	limit := a.Config.Agent.FixAttempts()
	if fix.attempt > limit {
		logs, err := a.ciLogs(ctx, ref, ci, failed)
		if err != nil {
			a.ciError(ref, w, err)
			return
		}
		a.endWait(w, "")
		w.giveUp = a.giveUpOutcome(pl, w, failed, logs, fix.attempt-1, limit)
		a.writeGiveUp(ctx, ref, w)
		return
	}
	limitOf := a.projectLimit(ref)
	a.mu.Lock()
	free, _, _ := a.hasSlot(ref, limitOf)
	a.mu.Unlock()
	if !free {
		a.waitFix(ref, w, prompt.FixCI)
		return
	}
	logs, err := a.ciLogs(ctx, ref, ci, failed)
	if err != nil {
		a.ciError(ref, w, err)
		return
	}
	fix.report = ciReport(w.sha, failed, logs)
	switch err := a.launch(ctx, pl); {
	case err == nil:
		a.unwatch(ref, "the CI failed; a fix run started")
	case errors.Is(err, errQueued):
		a.waitFix(ref, w, prompt.FixCI)
	default:
		a.logf("%s: start the fix run: %v; tried again at the next poll", ref, err)
	}
}

// ciLogs reads the logs of the first ciLogJobs failed checks that have one, by check index, trimmed.
func (a *Agent) ciLogs(ctx context.Context, ref forge.IssueRef, ci forge.CI, failed []forge.Check) (map[int]string, error) {
	logs := map[int]string{}
	for i, c := range failed {
		if c.Job == 0 || len(logs) == ciLogJobs {
			continue
		}
		raw, err := ci.CheckLog(ctx, ref.Owner, ref.Repo, c)
		if errors.Is(err, forge.ErrForbidden) {
			return nil, err
		}
		if err != nil {
			logs[i] = fmt.Sprintf("(the log could not be read: %v)", err)
			continue
		}
		logs[i] = trimLog(raw)
	}
	return logs, nil
}

// checkNames lists the failed checks as a claim names them.
func checkNames(failed []forge.Check) string {
	var names []string
	for _, c := range failed {
		names = append(names, "`"+strings.ReplaceAll(c.Name, "`", "'")+"`")
	}
	return strings.Join(names, ", ")
}

// ciReport is the failure report of a CI fix run: each failed check with what the forge says about it, and the end
// of its log when there is one. It is redacted.
func ciReport(sha string, failed []forge.Check, logs map[int]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Failed CI checks of commit %s:\n", sha)
	for i, c := range failed {
		fmt.Fprintf(&b, "\n## %s (%s)\n", c.Name, c.Conclusion)
		if c.URL != "" {
			fmt.Fprintf(&b, "URL: %s\n", c.URL)
		}
		if c.Description != "" {
			fmt.Fprintf(&b, "Description: %s\n", c.Description)
		}
		if len(c.FailedSteps) > 0 {
			fmt.Fprintf(&b, "Failed steps: %s\n", strings.Join(c.FailedSteps, ", "))
		}
		if log, ok := logs[i]; ok {
			fmt.Fprintf(&b, "End of the log:\n%s\n", log)
		}
	}
	return workspace.Redact(b.String())
}

// conflicted starts a fix run that merges the base into the conflicting change request of w. Past the fix limit, it
// puts the issue back at the end of the queue, as long as it went back fewer times than the limit, and makes it wait
// (reason conflict) after that (ADR-077). A fix run that finds no free slot waits for one: startFixes starts it as
// soon as a slot frees, before the queue and before a waiting CI fix (ADR-054).
func (a *Agent) conflicted(ctx context.Context, ref forge.IssueRef, w *watch) {
	fix := &fixInfo{cause: prompt.FixConflict, report: conflictReport(ref, w.cr, w.project.BaseBranch)}
	pl, err := a.fixPlan(ctx, w.project, ref, a.Config.Labels.Done, fix)
	switch {
	case err != nil:
		a.logf("%s: read the issue for its conflict: %v; tried again at the next poll", ref, err)
		return
	case pl == nil:
		a.unwatch(ref, "the issue no longer allows a fix run")
		return
	}
	limit := a.Config.Agent.FixAttempts()
	if fix.attempt > limit {
		a.endWait(w, "")
		if n := pl.requeues(); n < limit {
			w.giveUp = a.requeueOutcome(pl, w, fix.attempt-1, n+1, limit)
		} else {
			w.giveUp = a.conflictOutcome(pl, w, fix.attempt-1, limit, n)
		}
		a.writeGiveUp(ctx, ref, w)
		return
	}
	limitOf := a.projectLimit(ref)
	a.mu.Lock()
	free, _, _ := a.hasSlot(ref, limitOf)
	a.mu.Unlock()
	if !free {
		a.waitFix(ref, w, prompt.FixConflict)
		return
	}
	switch err := a.launch(ctx, pl); {
	case err == nil:
		a.unwatch(ref, "the change request conflicts with the base; a fix run started")
	case errors.Is(err, errQueued):
		a.waitFix(ref, w, prompt.FixConflict)
	default:
		a.logf("%s: start the fix run: %v; tried again at the next poll", ref, err)
	}
}

// crName is how the comments name change request cr of ref: #48 on GitHub, !48 on GitLab.
func crName(ref forge.IssueRef, cr int) string {
	if ref.Kind() == forge.GitLab {
		return fmt.Sprintf("!%d", cr)
	}
	return fmt.Sprintf("#%d", cr)
}

// conflictReport is the failure report of a conflict fix run of change request cr of ref.
func conflictReport(ref forge.IssueRef, cr int, base string) string {
	return fmt.Sprintf("Change request %s conflicts with the base branch %s.", crName(ref, cr), base)
}

// conflictOutcome is the wait (reason conflict) of a change request that kept conflicting with its base past the
// fix limit, after it went back to the queue requeued times: a summary of each fix run.
func (a *Agent) conflictOutcome(pl *plan, w *watch, made, limit, requeued int) *outcome {
	o := &outcome{Run: newID(), Ack: pl.ack(), msg: a.msg}
	cr := crName(pl.issue.Ref, w.cr)
	lead := fmt.Sprintf(a.msg.conflictFailed, cr, made, limit)
	if limit == 0 {
		lead = fmt.Sprintf(a.msg.conflictNoFixes, cr)
	}
	if requeued > 0 {
		lead += " " + fmt.Sprintf(a.msg.conflictRequeues, requeued, limit)
	}
	parts := append([]string{lead}, a.fixAttempts(pl)...)
	parts = append(parts, a.msg.ciReply)
	return o.set("waiting", marker.Conflict, a.msg.conflictTitle, parts...)
}

// requeueOutcome puts the issue of a change request that kept conflicting with its base past the fix limit back at
// the end of the queue, for its round-th time: its comment is the queued comment (reason conflict, with a run) that
// marks the issue to take up as a conflict fix run (ADR-077).
func (a *Agent) requeueOutcome(pl *plan, w *watch, made, round, limit int) *outcome {
	o := &outcome{Run: newID(), Ack: pl.ack(), msg: a.msg}
	return o.set(marker.Queued, marker.Conflict, a.msg.requeueTitle, fmt.Sprintf(a.msg.requeued, crName(pl.issue.Ref, w.cr), made, round, limit))
}

// fixAttempts is the list of the fix runs since the last reset, as a wait shows them, or nothing.
func (a *Agent) fixAttempts(pl *plan) []string {
	sums := pl.fixSummaries()
	if len(sums) == 0 {
		return nil
	}
	var lines []string
	for i, s := range sums {
		lines = append(lines, "- "+fmt.Sprintf(a.msg.ciAttempt, i+1)+": "+strings.Join(strings.Fields(s), " "))
	}
	return []string{"**" + a.msg.ciAttempts + "**\n\n" + strings.Join(lines, "\n")}
}

// giveUpOutcome is the wait (reason ci) of a CI that failed past the fix limit: the failed checks, a summary of each
// fix run, and the ends of the logs.
func (a *Agent) giveUpOutcome(pl *plan, w *watch, failed []forge.Check, logs map[int]string, made, limit int) *outcome {
	o := &outcome{Run: newID(), Ack: pl.ack(), msg: a.msg}
	cr := crName(pl.issue.Ref, w.cr)
	lead := fmt.Sprintf(a.msg.ciFailed, cr, made, limit)
	if limit == 0 {
		lead = fmt.Sprintf(a.msg.ciNoFixes, cr)
	}
	var checks []string
	for _, c := range failed {
		line := "- `" + strings.ReplaceAll(c.Name, "`", "'") + "` (" + c.Conclusion + ")"
		if c.URL != "" {
			line += " " + c.URL
		}
		checks = append(checks, line)
	}
	parts := []string{lead, "**" + a.msg.ciChecks + "**\n\n" + workspace.Redact(strings.Join(checks, "\n"))}
	parts = append(parts, a.fixAttempts(pl)...)
	for i, c := range failed {
		if log, ok := logs[i]; ok {
			parts = append(parts, "<details><summary>"+fmt.Sprintf(a.msg.ciLog, c.Name)+"</summary>\n\n```\n"+tail(log)+"\n```\n\n</details>")
		}
	}
	parts = append(parts, a.msg.ciReply)
	return o.set("waiting", marker.CI, a.msg.ciTitle, parts...)
}

// writeGiveUp writes back the kept wait of w, or the queued comment of a conflict fix put back in the queue, which
// then enters the queue at once (ADR-077); a failure is tried again at the next poll. Call it with pollMu held.
func (a *Agent) writeGiveUp(ctx context.Context, ref forge.IssueRef, w *watch) {
	if err := a.writeBack(ctx, ref, w.giveUp); err != nil {
		a.logf("%s: write back the wait past the fix limit: %v; tried again at the next poll", ref, err)
		return
	}
	if w.giveUp.State == marker.Queued {
		a.unwatch(ref, "past the limit of fix runs, the issue went back to the queue ("+w.giveUp.Reason+")")
		a.Audit.Log("run.requeued", map[string]any{"issue": ref.String(), "run": w.giveUp.Run, "reason": w.giveUp.Reason})
		a.resume(w.project, ref)
		return
	}
	a.unwatch(ref, "past the limit of fix runs, the issue waits ("+w.giveUp.Reason+")")
	if ref.Kind() == forge.GitLab {
		a.keepNotes(a.ctx, w.project, ref)
	}
}

// fixSummaries are the summaries of the fix runs since the last reset that ended done, oldest first.
func (pl *plan) fixSummaries() []string {
	from := 0
	for i := len(pl.comments) - 1; i >= 0; i-- {
		if m := pl.agentMarker(i); pl.kinds[i] == trust.Instruction || m != nil && m.State == marker.Running && m.Mode != "" {
			from = i + 1
			break
		}
	}
	var out []string
	inFix := false
	for i := from; i < len(pl.comments); i++ {
		m := pl.agentMarker(i)
		switch {
		case m == nil:
		case m.State == marker.Running:
			inFix = m.Reason == marker.Fix
		case m.State == marker.Done && inFix:
			out = append(out, doneSummary(pl.comments[i].Body))
			inFix = false
		}
	}
	return out
}

// doneSummary is the summary of a done post: what follows its heading and the line naming the change request.
func doneSummary(body string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if n := len(lines); n > 0 && strings.HasPrefix(strings.TrimSpace(lines[n-1]), "<!-- switchboard ") {
		lines = lines[:n-1]
	}
	parts := strings.Split(strings.TrimSpace(strings.Join(lines, "\n")), "\n\n")
	if len(parts) < 3 {
		return ""
	}
	return strings.TrimSpace(strings.Join(parts[2:], "\n\n"))
}
