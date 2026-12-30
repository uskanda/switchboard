package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uskanda/switchboard/internal/claudecode"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/mergerules"
	"github.com/uskanda/switchboard/internal/prompt"
	"github.com/uskanda/switchboard/internal/state"
	"github.com/uskanda/switchboard/internal/trust"
	"github.com/uskanda/switchboard/internal/workspace"
)

// The review run (ADR-089, ADR-090). In a project the merge gate may merge (projects[].merge always or auto), the
// agent's own done commit is read once more after its CI passed, by a run of its own that only reads: a new session,
// in a worktree of its own that holds the commit alone, which is not shown what the run that made the change said
// about it. Its answer becomes a note on the issue (state=note reason=review), which the gate reads. Findings that
// stop a merge start a fix run. The agent writes the marker's values itself, from the values the run declared; a run
// that did not declare every value has not answered.

// ReviewSchema is the JSON schema of the declaration that ends a review run.
const ReviewSchema = `{"type":"object","additionalProperties":false,"required":["blocking","floor","critical","single","summary"],` +
	`"properties":{"blocking":{"type":"array","items":{"type":"object","additionalProperties":false,` +
	`"required":["file","line","body"],"properties":{"file":{"type":"string"},"line":{"type":"integer","minimum":0},` +
	`"body":{"type":"string"}}}},"floor":{"type":"string","enum":["yes","no"]},` +
	`"critical":{"type":"string","enum":["yes","no","unsure"]},"single":{"type":"string","enum":["yes","no"]},` +
	`"summary":{"type":"string"}}}`

// ReviewFinding is one finding that stops a merge: where it is (File may be empty, Line 0) and what is wrong.
type ReviewFinding struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

// ReviewDeclaration is how a review run ends, as claude declared it. Blocking is a pointer, so that a declaration
// without the key is told from one with no findings.
type ReviewDeclaration struct {
	Blocking *[]ReviewFinding `json:"blocking"`
	Floor    string           `json:"floor"`
	Critical string           `json:"critical"`
	Single   string           `json:"single"`
	Summary  string           `json:"summary"`
}

// What a review note shows at most: the findings listed, and the length of a finding and of the summary, in bytes.
const (
	maxFindings   = 20
	maxFindingLen = 600
	maxSummaryLen = 4000
)

// reviewDeclaration reads the declaration of a review run from res, or says why the run gave no answer. Every value
// must be there and be one the schema names: none is filled in.
func reviewDeclaration(res *claudecode.Result) (*ReviewDeclaration, string) {
	raw, problem := structured(res)
	if problem != "" {
		return nil, problem
	}
	var d ReviewDeclaration
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, "the structured output does not match the schema: " + err.Error()
	}
	oneOf := func(v string, allowed ...string) bool {
		for _, a := range allowed {
			if v == a {
				return true
			}
		}
		return false
	}
	switch {
	case d.Blocking == nil:
		return nil, `the structured output has no "blocking"`
	case !oneOf(d.Floor, marker.Yes, marker.No):
		return nil, fmt.Sprintf(`the structured output has the "floor" %q`, d.Floor)
	case !oneOf(d.Critical, marker.Yes, marker.No, marker.Unsure):
		return nil, fmt.Sprintf(`the structured output has the "critical" %q`, d.Critical)
	case !oneOf(d.Single, marker.Yes, marker.No):
		return nil, fmt.Sprintf(`the structured output has the "single" %q`, d.Single)
	case strings.TrimSpace(d.Summary) == "":
		return nil, "the structured output has no summary"
	}
	for i, f := range *d.Blocking {
		if strings.TrimSpace(f.Body) == "" || f.Line < 0 {
			return nil, fmt.Sprintf("finding %d of the structured output has no body, or a line below 0", i+1)
		}
	}
	return &d, ""
}

// reviewTools are the tools of a review run: those of a plan run without the web search.
var reviewTools = []string{"Bash", "Read", "Glob", "Grep"}

// reviewSettings are what a review run may do: read, search and look at the history. It gets none of the rules the
// user added (agent.allow_tools_extra, the project's, the grants of the web inbox) and no web access: what it reads is
// the change itself, which may hold text written to steer it. git runs outside the sandbox, as in every run
// (gitUnsandboxed). Whatever the run writes in its worktree goes away with the worktree, and its answer with it.
func reviewSettings() claudecode.Settings {
	allow := append([]string{"Read", "Glob", "Grep"}, claudecode.Commands("git status", "git diff", "git log")...)
	allow = append(allow, claudecode.Commands(gitRead...)...)
	deny := append([]string{"NotebookEdit", "WebFetch", "WebSearch", "Edit", "Write"},
		claudecode.Commands("git add", "git commit", "git push", "git rebase", "git merge", "make", "gh")...)
	return claudecode.Settings{Allow: allow, Deny: deny, Unsandboxed: gitUnsandboxed}
}

// activeReview is a review run that goes on.
type activeReview struct {
	cancel context.CancelFunc
	run    string
	// superseded is set when a run of the issue was to start meanwhile: the review run is stopped, its answer is
	// dropped, and the issue is considered again once it has stopped.
	superseded bool
}

// reviewing reports whether a review run of ref goes on.
func (a *Agent) reviewing(ref forge.IssueRef) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reviews[ref] != nil
}

// stopReview stops the review run of ref, if one goes on, for why. Its answer is not posted.
func (a *Agent) stopReview(ref forge.IssueRef, why string) {
	a.mu.Lock()
	rv := a.reviews[ref]
	a.mu.Unlock()
	if rv == nil {
		return
	}
	a.logf("%s: stopping review run %s: %s", ref, rv.run, why)
	a.Audit.Log("review.cancel", map[string]any{"issue": ref.String(), "run": rv.run, "reason": why})
	rv.cancel()
}

// projectNow is the project of ref as configured now, and whether this host handles one.
func (a *Agent) projectNow(ref forge.IssueRef) (config.Project, bool) {
	for _, p := range a.projectList() {
		if inProject(ref, p) {
			return p, true
		}
	}
	return config.Project{}, false
}

// reviewAfterCI marks the commit of w to be reviewed, at the end of a CI stage that passed, and looks at once whether
// its review can start. Only the agent's own done is reviewed, and only in a project the gate may merge, as configured
// now: a commit pushed from outside switchboard is not (the gate never merges one), nor is any commit of a project
// with merge never. Call it with pollMu held.
func (a *Agent) reviewAfterCI(ctx context.Context, ref forge.IssueRef, w *watch) {
	if w.outside || w.adoptFrom != "" || w.adoptDone != nil {
		return
	}
	if p, ok := a.projectNow(ref); !ok || !p.Reviewed() {
		return
	}
	a.mu.Lock()
	w.review, w.reviewSince = true, a.now()
	a.mu.Unlock()
	a.checkReview(ctx, ref, w)
}

// endReview settles the review of w, for why: nothing more is done about the commit's review.
func (a *Agent) endReview(ref forge.IssueRef, w *watch, why string) {
	a.mu.Lock()
	was := w.review
	w.review, w.reviewSince, w.reviewNote = false, time.Time{}, ""
	a.mu.Unlock()
	if was {
		a.logf("%s: the review of %s is settled: %s", ref, w.sha, why)
	}
}

// startReviews looks at the commits whose review is not settled: it starts the review runs that wait for a slot,
// posts the notes that could not be posted, and starts the fix runs of findings that wait for a slot, by the time each
// began to wait, then by ref. A commit that needs a slot is read only when its project has one free and the host is
// not paused: a review never enters the queue and posts no queued comment. drain calls it after startFixes and before
// the queue, with pollMu held.
func (a *Agent) startReviews(ctx context.Context) {
	type wait struct {
		ref   forge.IssueRef
		since time.Time
	}
	a.mu.Lock()
	var waits []wait
	for ref, w := range a.watches {
		if w.review && a.active[ref] == nil && a.reviews[ref] == nil {
			waits = append(waits, wait{ref, w.reviewSince})
		}
	}
	a.mu.Unlock()
	sort.Slice(waits, func(i, j int) bool {
		if !waits[i].since.Equal(waits[j].since) {
			return waits[i].since.Before(waits[j].since)
		}
		return waits[i].ref.String() < waits[j].ref.String()
	})
	for _, rw := range waits {
		if ctx.Err() != nil {
			return
		}
		limit := a.projectLimit(rw.ref)
		a.mu.Lock()
		slot, _, _ := a.hasSlot(rw.ref, limit)
		w := a.watches[rw.ref]
		still := w != nil && w.review && a.active[rw.ref] == nil && a.reviews[rw.ref] == nil
		kept := still && w.reviewNote != ""
		a.mu.Unlock()
		// A note that waits to be posted needs no slot.
		if still && (slot || kept) && !a.limited(rw.ref) {
			a.checkReview(ctx, rw.ref, w)
		}
	}
}

// checkReview reads the issue of w, whose commit is to be reviewed, and does what its review needs next: start the
// review run, post the note a review run left, start a fix run of the findings, or make the issue wait (reason review)
// past the fix limit. What was reviewed is read from the issue, not kept on the host: a commit whose review note is on
// the issue is not reviewed again, whoever posted the note and whenever. Call it with pollMu held.
func (a *Agent) checkReview(ctx context.Context, ref forge.IssueRef, w *watch) {
	p, ok := a.projectNow(ref)
	if !ok || !p.Reviewed() {
		a.endReview(ref, w, "the gate no longer merges the project")
		return
	}
	fix := &fixInfo{cause: prompt.FixReview}
	pl, err := a.fixPlan(ctx, p, ref, a.Config.Labels.Done, fix)
	switch {
	case a.noteLimit(ref, err):
		return
	case err != nil:
		a.logf("%s: read the issue for its review: %v; tried again at the next poll", ref, err)
		return
	case pl == nil:
		a.endReview(ref, w, "the issue is no longer done")
		return
	}
	di, ni := pl.doneAndNote()
	switch d := pl.markerAt(di); {
	case d == nil || d.SHA != w.sha || d.CR != w.cr:
		a.endReview(ref, w, "the latest done of the issue names another commit")
		return
	case d.Origin == marker.OriginOutside:
		a.endReview(ref, w, "the commit was pushed from outside switchboard")
		return
	case d.Host != a.Config.Host.Name:
		// Should a mistake in the configuration put two hosts in charge of the project, only the one that made the
		// change reviews it: a review run claims nothing, and the other host may not have the commit.
		a.endReview(ref, w, "host "+d.Host+" made the change")
		return
	case pl.hasReply():
		// The issue is about to run on the reply; the done that run ends with is reviewed.
		a.endReview(ref, w, "an instruction came after the done")
		return
	}
	note, body := pl.markerAt(ni), ""
	if note != nil {
		body = pl.comments[ni].Body
	}
	// The change request is read every reconcile_interval once its CI is over, and a review may have waited longer
	// than that for a slot: one that was merged or closed meanwhile, or moved on to another commit, gets neither a
	// review run nor a fix run.
	ci, ok := a.forgeOf(ref).(forge.CI)
	if !ok {
		a.endReview(ref, w, "the forge client cannot read the change request")
		return
	}
	st, err := ci.ChangeRequestHead(ctx, ref.Owner, ref.Repo, w.cr)
	switch {
	case a.noteLimit(ref, err):
		return
	case err != nil:
		a.logf("%s: read the change request for its review: %v; tried again at the next poll", ref, err)
		return
	case st.State != forge.CROpen:
		a.endReview(ref, w, "the change request was "+st.State)
		return
	case st.Head != w.sha:
		a.endReview(ref, w, "the change request moved on to another commit")
		return
	}
	if pi := pl.unfixedReview(di); note == nil && pi >= 0 {
		// The fix run left the commit as the review read it. A second review of the same commit would only ask again
		// until one answer differs: a person reads the findings and the fix run's answer.
		a.endReview(ref, w, "the fix run left the commit as the review read it")
		w.giveUp = a.reviewOutcome(pl, w, pl.comments[pi].Body, fmt.Sprintf(a.msg.reviewUnchanged, crName(ref, w.cr)))
		a.writeGiveUp(ctx, ref, w)
		return
	}
	a.mu.Lock()
	kept := w.reviewNote
	a.mu.Unlock()
	if note == nil && kept != "" {
		c, err := a.forgeOf(ref).PostComment(ctx, ref, kept)
		if err != nil {
			if !a.noteLimit(ref, err) {
				a.logf("%s: post the review note: %v; tried again at the next poll", ref, err)
			}
			return
		}
		note, _ = marker.Parse(kept)
		body = kept
		// The plan was read before the post: the note joins it here, so that a fix run started from it reads the note.
		// The issue is not read again for it, since a read that does not show the new comment yet would start a
		// second review run.
		posted := *c
		posted.Body = kept
		pl.comments, pl.kinds = append(pl.comments, posted), append(pl.kinds, trust.AgentPost)
		a.Audit.Log("comment.posted", map[string]any{"issue": ref.String(), "run": note.Run, "comment": c.ID, "state": marker.Note, "reason": marker.Review})
	}
	if note == nil {
		a.startReview(p, pl, w)
		return
	}
	a.mu.Lock()
	w.reviewNote = "" // posted, now or by a post whose answer was lost
	a.mu.Unlock()
	n, ok := note.ReviewAnswer()
	if !ok {
		a.endReview(ref, w, "the review gave no answer")
		return
	}
	if n == 0 {
		a.endReview(ref, w, "the review found nothing that stops a merge")
		return
	}
	limit := a.Config.Agent.FixAttempts()
	if fix.attempt > limit {
		a.endReview(ref, w, "the review found something past the limit of fix runs")
		lead := fmt.Sprintf(a.msg.reviewFailed, crName(ref, w.cr), fix.attempt-1, limit)
		if limit == 0 {
			lead = fmt.Sprintf(a.msg.reviewNoFixes, crName(ref, w.cr))
		}
		w.giveUp = a.reviewOutcome(pl, w, body, lead)
		a.writeGiveUp(ctx, ref, w)
		return
	}
	limitOf := a.projectLimit(ref)
	a.mu.Lock()
	free, _, _ := a.hasSlot(ref, limitOf)
	a.mu.Unlock()
	if !free {
		return // startReviews starts the fix run once a slot is free
	}
	switch err := a.launch(ctx, pl); {
	case err == nil:
		a.unwatch(ref, "the review found something that stops a merge; a fix run started")
	case errors.Is(err, errQueued):
	default:
		a.logf("%s: start the fix run of the review: %v; tried again at the next poll", ref, err)
	}
}

// markerAt is the marker of the agent's post at index i, or nil when i is no index or the comment is no post of the
// agent.
func (pl *plan) markerAt(i int) *marker.Marker {
	if i < 0 || i >= len(pl.comments) {
		return nil
	}
	return pl.agentMarker(i)
}

// doneAndNote finds the agent's latest done post, and the latest review note after it when that note names the same
// commit and change request: their indexes in pl.comments, each -1 when there is none.
func (pl *plan) doneAndNote() (done, note int) {
	note = -1
	for i := len(pl.comments) - 1; i >= 0; i-- {
		m := pl.agentMarker(i)
		switch {
		case m == nil:
		case m.IsReview():
			if note < 0 {
				note = i
			}
		case m.State == marker.Done:
			if n := pl.markerAt(note); n != nil && (n.SHA != m.SHA || n.CR != m.CR) {
				note = -1
			}
			return i, note
		}
	}
	return -1, -1
}

// unfixedReview is the index of the review note whose findings the done post at index done answers without a new
// commit, or -1: the done is that of a fix run for a review (fix=review), and the last review note before it found
// something in the very commit the done names.
func (pl *plan) unfixedReview(done int) int {
	d := pl.markerAt(done)
	if d == nil || d.Fix != marker.Review {
		return -1
	}
	for i := done - 1; i >= 0; i-- {
		m := pl.agentMarker(i)
		if m == nil || !m.IsReview() {
			continue
		}
		if n, ok := m.ReviewAnswer(); ok && n > 0 && m.SHA == d.SHA && m.CR == d.CR {
			return i
		}
		return -1
	}
	return -1
}

// isReviewNote reports whether comment i is a review note of the agent.
func (pl *plan) isReviewNote(i int) bool {
	m := pl.markerAt(i)
	return m != nil && m.IsReview()
}

// reviewOfLastDone is the review note on the agent's latest done, without its marker, when that review gave an
// answer; otherwise "". A run of the issue reads it as data.
func (pl *plan) reviewOfLastDone() string {
	_, ni := pl.doneAndNote()
	n := pl.markerAt(ni)
	if n == nil {
		return ""
	}
	if _, ok := n.ReviewAnswer(); !ok {
		return ""
	}
	return withoutMarker(pl.comments[ni].Body)
}

// withoutMarker is the body of a post of the agent without the marker on its last line.
func withoutMarker(body string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if n := len(lines); n > 0 && strings.HasPrefix(strings.TrimSpace(lines[n-1]), "<!-- switchboard ") {
		lines = lines[:n-1]
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// startReview starts the review run of the commit of w, when a slot is free and nobody holds the issue; otherwise the
// commit keeps waiting for startReviews. The run takes a slot and the issue's lock, as a run of the issue does. Its
// end keeps the note on the watch and reads the issue again (checkReview), in turn with the polls. Call it with pollMu
// held.
func (a *Agent) startReview(p config.Project, pl *plan, w *watch) {
	ref := pl.issue.Ref
	limit := a.projectLimit(ref)
	a.mu.Lock()
	if a.active[ref] != nil || a.reviews[ref] != nil {
		a.mu.Unlock()
		return
	}
	if ok, _, _ := a.hasSlot(ref, limit); !ok {
		a.mu.Unlock()
		return
	}
	unlockIssue, err := a.State.Lock(lockName(ref))
	if err != nil {
		a.mu.Unlock()
		if !errors.Is(err, state.ErrLocked) {
			a.logf("%s: lock the issue for its review: %v; tried again at the next poll", ref, err)
		}
		return
	}
	runCtx, cancel := context.WithCancel(a.ctx)
	rv := &activeReview{cancel: cancel, run: newID()}
	a.reviews[ref] = rv
	a.wg.Add(1)
	sha, cr := w.sha, w.cr
	a.mu.Unlock()
	a.logf("%s: review run %s started for %s", ref, rv.run, sha)
	go func() {
		defer a.wg.Done()
		note := a.runReview(runCtx, p, pl, rv.run, sha, cr)
		cancel()
		unlockIssue()
		// The note is kept and the slot given back in one step: a poll in between finds either the run or its note,
		// and never starts a second run for the commit.
		// A review run stopped for a run of the issue leaves no note. The commit stays to be reviewed: should that
		// run not start after all, the commit is reviewed again; a reply still on the issue settles it (checkReview).
		a.mu.Lock()
		delete(a.reviews, ref)
		superseded := rv.superseded
		if cur := a.watches[ref]; note != "" && !superseded && cur != nil && cur.review && cur.sha == sha && cur.cr == cr {
			cur.reviewNote = note
		}
		a.mu.Unlock()
		if a.ctx.Err() != nil {
			return
		}
		a.pollMu.Lock()
		defer a.pollMu.Unlock()
		if superseded {
			a.resume(p, ref)
		}
		a.fill(a.ctx) // posts the note and acts on it (startReviews), then hands the slot on
		a.retune()
	}()
}

// runReview runs the review of commit sha of pl's issue and returns its note with the marker, or "" when nothing is
// to be posted: the run was stopped, or it hit a usage limit and the commit is reviewed after the pause.
func (a *Agent) runReview(ctx context.Context, p config.Project, pl *plan, run, sha string, cr int) string {
	ref := pl.issue.Ref
	a.Audit.Log("review.started", map[string]any{"issue": ref.String(), "run": run, "sha": sha, "cr": cr})
	d, problem, quiet := a.review(ctx, p, pl, run, sha)
	if quiet || a.ctx.Err() != nil {
		a.logf("%s: review run %s ended without a note", ref, run)
		a.Audit.Log("review.canceled", map[string]any{"issue": ref.String(), "run": run, "sha": sha})
		return ""
	}
	m := marker.Marker{Host: a.Config.Host.Name, Run: run, State: marker.Note, Reason: marker.Review, At: a.now(), SHA: sha, CR: cr, Result: marker.ResultError}
	commit := "`" + shortCommit(sha) + "`"
	body := ""
	if d != nil {
		_ = a.State.WriteJSON(filepath.Join("runs", run, "review.json"), d)
		body = a.reviewBody(commit, d)
		if workspace.HasSecret(body) {
			a.Audit.Log("comment.withheld", map[string]any{"issue": ref.String(), "run": run})
			d, problem = nil, fmt.Sprintf(a.msg.withheld, run)
		}
	}
	fields := map[string]any{"issue": ref.String(), "run": run, "sha": sha, "cr": cr, "result": marker.ResultError}
	if d == nil {
		// Without an answer the marker carries none of its values: nothing reads a guess.
		body = "### " + fmt.Sprintf(a.msg.reviewErrorTitle, commit) + "\n\n" + a.msg.reviewLead + "\n\n" + workspace.Redact(problem)
		fields["error"] = workspace.Redact(problem)
	} else {
		n := len(*d.Blocking)
		m.Result, m.Blocking, m.Floor, m.Critical, m.Single = marker.ResultOK, &n, d.Floor, d.Critical, d.Single
		fields["result"], fields["blocking"], fields["floor"], fields["critical"], fields["single"] = marker.ResultOK, n, d.Floor, d.Critical, d.Single
	}
	text := body + "\n\n" + m.Format() + "\n"
	a.checkComment(ref, run, "comment.md", text)
	a.logf("%s: review run %s ended: %s", ref, run, fields["result"])
	a.Audit.Log("review.ended", fields)
	return text
}

// review runs claude over commit sha, in a worktree of its own, and reads its declaration. It returns the
// declaration, or why there is none; quiet says that nothing is to be posted about it.
func (a *Agent) review(ctx context.Context, p config.Project, pl *plan, run, sha string) (d *ReviewDeclaration, problem string, quiet bool) {
	is := pl.issue
	// The run reads the commit alone, apart from the issue's worktree: what the run that made the change left
	// uncommitted there is no part of the change, and nothing the review run writes reaches a later run of the issue.
	sp := a.spaceOf(p, is.Ref)
	sp.Review = true
	dir, err := sp.PrepareReview(ctx, sha)
	if err != nil {
		return nil, fmt.Sprintf(a.msg.prepare, workspace.Redact(err.Error())), ctx.Err() != nil
	}
	req, problem := a.reviewRequest(ctx, p, pl, sp, dir, run, sha)
	var res *claudecode.Result
	if problem == "" {
		res, err = claudecode.Run(ctx, req)
		a.addCost(res)
	}
	// A review changes nothing; whatever the run changed anyway goes away with its worktree, and its answer too. The
	// worktree is removed also while the agent stops; one left behind is replaced by the next review of the issue.
	endCtx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), time.Minute)
	changed, rerr := sp.EndReview(endCtx, sha)
	cancel()
	switch {
	case problem != "":
		return nil, problem, ctx.Err() != nil
	case err != nil:
		return nil, fmt.Sprintf(a.msg.start, err), ctx.Err() != nil
	case res.Canceled:
		return nil, "", true
	case res.Limit != nil:
		// The service refused the run on a limit: the host pauses, and the commit is reviewed once the pause ends
		// (ADR-053). Nothing is posted: a review is no run of the issue.
		until := a.pauseForLimit(res.Limit)
		a.logf("%s: review run %s hit a usage limit (%s): %s", is.Ref, run, res.Limit.Kind, res.Limit.Message)
		a.Audit.Log("review.limited", map[string]any{"issue": is.Ref.String(), "run": run, "kind": res.Limit.Kind, "until": until.UTC().Format(time.RFC3339)})
		return nil, "", true
	case rerr != nil:
		return nil, fmt.Sprintf(a.msg.prepare, workspace.Redact(rerr.Error())), false
	case changed:
		return nil, a.msg.reviewChanged, false
	case res.TimedOut:
		return nil, fmt.Sprintf(a.msg.timeout, a.Config.Agent.Timeout), false
	case res.MaxTurns():
		return nil, fmt.Sprintf(a.msg.maxTurns, a.Config.Agent.MaxTurns), false
	}
	d, why := reviewDeclaration(res)
	switch {
	case why != "" && res.IsError:
		return nil, fmt.Sprintf(a.msg.failed, why), false
	case why != "":
		return nil, fmt.Sprintf(a.msg.noDeclaration, why), false
	}
	return d, "", false
}

// reviewRequest is the start of the review run of commit sha in the review worktree dir of sp, or why it cannot
// start.
func (a *Agent) reviewRequest(ctx context.Context, p config.Project, pl *plan, sp *workspace.Space, dir, run, sha string) (claudecode.Request, string) {
	is := pl.issue
	none := claudecode.Request{}
	// The Claude Code configuration of the commit would be the review run's own: one that differs from the base
	// branch's is not handed to it.
	if err := sp.CheckClaudeConfig(ctx); err != nil {
		return none, fmt.Sprintf(a.msg.reviewConfig, err)
	}
	in := prompt.ReviewInput{Ref: is.Ref, Title: is.Title, Body: is.Body, Base: p.BaseBranch, SHA: sha, Nonce: newID()}
	for i, c := range pl.comments {
		if pl.kinds[i] == trust.Instruction {
			in.Comments = append(in.Comments, prompt.Comment{Kind: prompt.Trusted, ID: c.ID, Author: c.Author.Login, Body: c.Body})
		}
	}
	// The notes come from the rules on the base branch, as fetched just now: never from the commit under review,
	// which could have rewritten them. A project at always gets them too: the gate can lower it to auto, and then
	// judges by this run's answer to what is critical.
	data, found, err := sp.BaseFile(ctx, mergerules.Path)
	if err != nil {
		return none, fmt.Sprintf(a.msg.prepare, workspace.Redact(err.Error()))
	}
	if found {
		rules, err := mergerules.Parse(data)
		if err != nil {
			return none, fmt.Sprintf(a.msg.reviewRules, "`"+mergerules.Path+"`", err)
		}
		in.Notes = rules.Notes
	}
	req := claudecode.Request{
		Binary: a.Config.Claude.Binary, Dir: dir, RunDir: a.runDir(run), SessionID: newUUID(),
		SystemPrompt: prompt.ReviewSystem(a.Config.Comments.Language, p.BaseBranch), Prompt: prompt.BuildReview(in),
		Settings: reviewSettings(), MaxTurns: a.Config.Agent.MaxTurns, Schema: ReviewSchema,
		Auth: a.Config.Claude.Auth, Timeout: a.Config.Agent.Timeout,
		IntGrace: a.IntGrace, TermGrace: a.TermGrace, Env: a.Env, Tools: reviewTools,
	}
	m := a.Config.Agent.ModelFor(config.ReviewRun)
	req.Model, req.Effort = m.Model, m.Effort
	if err := os.MkdirAll(req.RunDir, 0o700); err != nil {
		return none, fmt.Sprintf(a.msg.prepare, err)
	}
	req.Settings.DenyRead = denyRead(homeOf(a.Env), a.Config.Path, a.State.Path, dir)
	if cache := goCacheDir(a.Env); cache != "" {
		if err := os.MkdirAll(cache, 0o700); err != nil {
			return none, fmt.Sprintf(a.msg.prepare, err)
		}
		req.Settings.AllowWrite, req.GoCache = []string{cache}, cache
	}
	if err := a.checkSandbox(ctx); err != nil {
		return none, fmt.Sprintf(a.msg.sandbox, err)
	}
	if err := a.writeLaunch(req.RunDir, launchOf(req, sha)); err != nil {
		return none, fmt.Sprintf(a.msg.prepare, err)
	}
	return req, ""
}

// oneLine is s on one line, with backquotes replaced, cut to at most max bytes at a rune boundary.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "'")), " ")
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// findingLines lists the findings as a review note shows them: at most maxFindings, each on one line.
func (a *Agent) findingLines(fs []ReviewFinding) string {
	var lines []string
	for i, f := range fs {
		if i == maxFindings {
			lines = append(lines, fmt.Sprintf(a.msg.reviewMore, len(fs)-maxFindings))
			break
		}
		at := ""
		if file := oneLine(f.File, 200); file != "" {
			if f.Line > 0 {
				file += ":" + strconv.Itoa(f.Line)
			}
			at = "`" + file + "` "
		}
		lines = append(lines, "- "+at+oneLine(f.Body, maxFindingLen))
	}
	return strings.Join(lines, "\n")
}

// reviewBody is the note of a review run that answered, without its marker: the findings first, then the three
// answers and the summary. commit names the commit, in backquotes.
func (a *Agent) reviewBody(commit string, d *ReviewDeclaration) string {
	word := func(v string) string {
		switch v {
		case marker.Yes:
			return a.msg.reviewYes
		case marker.No:
			return a.msg.reviewNo
		}
		return a.msg.reviewUnsure
	}
	parts := []string{"### " + fmt.Sprintf(a.msg.reviewTitle, commit), a.msg.reviewLead}
	if len(*d.Blocking) > 0 {
		parts = append(parts, "**"+a.msg.reviewFindings+"**", a.findingLines(*d.Blocking))
	} else {
		parts = append(parts, a.msg.reviewNone)
	}
	answers := []string{
		"- " + fmt.Sprintf(a.msg.reviewFloor, word(d.Floor)),
		"- " + fmt.Sprintf(a.msg.reviewCritical, word(d.Critical)),
		"- " + fmt.Sprintf(a.msg.reviewSingle, word(d.Single)),
	}
	summary := strings.TrimSpace(d.Summary)
	if len(summary) > maxSummaryLen {
		cut := maxSummaryLen
		for cut > 0 && !utf8.RuneStart(summary[cut]) {
			cut--
		}
		summary = summary[:cut] + "…"
	}
	parts = append(parts, "**"+a.msg.reviewAnswers+"**", strings.Join(answers, "\n"), "**"+a.msg.reviewSummary+"**", summary)
	return strings.Join(parts, "\n\n")
}

// findingsOf is the list of findings of a review note, as reviewBody wrote it: the lines of the list under the note's
// first bold heading.
func findingsOf(note string) string {
	var lines []string
	in := false
	for _, l := range strings.Split(note, "\n") {
		switch {
		case strings.HasPrefix(l, "**"):
			if in {
				return strings.Join(lines, "\n")
			}
			in = true
		case in && strings.TrimSpace(l) != "":
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// reviewOutcome is the wait (reason review) of a change whose review still finds something that no fix run will
// take up: lead says why, then come the findings of the note and a summary of each fix run.
func (a *Agent) reviewOutcome(pl *plan, w *watch, note, lead string) *outcome {
	o := &outcome{Run: newID(), Ack: pl.ack(), msg: a.msg}
	parts := []string{lead}
	if list := findingsOf(withoutMarker(note)); list != "" {
		parts = append(parts, "**"+a.msg.reviewFindings+"**\n\n"+list)
	}
	parts = append(parts, a.fixAttempts(pl)...)
	parts = append(parts, a.msg.ciReply)
	return o.set("waiting", marker.Review, a.msg.reviewWaitTitle, parts...)
}
