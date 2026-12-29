package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/uskanda/switchboard/internal/claudecode"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/cron"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/labels"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/notify"
	"github.com/uskanda/switchboard/internal/workspace"
)

// checkRetry is how long a check waits after its worktree could not be prepared (the forge does not answer, say).
const checkRetry = 10 * time.Minute

// checkKey names a scheduled check: the ref of its project and its name.
type checkKey struct{ project, name string }

func (k checkKey) String() string { return k.project + " check " + k.name }

// activeCheck is a check that runs now. It takes a slot, as the run of an issue does.
type activeCheck struct {
	ref forge.IssueRef // its project; no issue number
	run string
}

// checkRecord is what this host keeps of a check, in checks/<owner>/<repo>/<name>.json: what the forge cannot hold.
type checkRecord struct {
	Project string `json:"project"`
	Check   string `json:"check"`
	// Schedule is the expression Since counts for; when the configuration names another one, counting starts anew.
	Schedule string `json:"schedule"`
	// Since is the time after which the next time of the schedule makes the check due: the start of its last finished
	// run, or when the check was first seen. A run that was stopped does not move it, so the check runs again.
	Since   time.Time `json:"since"`
	Run     string    `json:"run,omitempty"`
	State   string    `json:"state,omitempty"` // running, finished, canceled, unprepared
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	Result  string    `json:"result,omitempty"` // marker.CheckFailed or marker.CheckPassed
	Issue   int       `json:"issue,omitempty"`  // the last issue the check wrote to
	// Settled is the issue the agent closed, or left open for its run, when the check passed; it does not close that one
	// while the check goes on passing.
	Settled int `json:"settled,omitempty"`
	// Starts are the times at which the check started a run by itself (on_failure), kept for a week to bound them,
	// and StartedOn is the issue it last did so on: only there does a start label the agent put start a run.
	Starts    []time.Time `json:"starts,omitempty"`
	StartedOn int         `json:"started_on,omitempty"`
	// Output is the end of the output of the last failure, for the run that fixes it; empty once the check passed.
	Output string `json:"output,omitempty"`
	// Report, when set, is a result not written to the forge yet; each poll tries again.
	Report *checkResult `json:"report,omitempty"`
}

// checkResult is how one run of a check went.
type checkResult struct {
	Run      string `json:"run"`
	Commit   string `json:"commit"`
	Failed   bool   `json:"failed"`
	Command  string `json:"command,omitempty"` // the command that failed
	TimedOut bool   `json:"timed_out,omitempty"`
	Exit     int    `json:"exit,omitempty"`
	Output   string `json:"output,omitempty"` // the end of its output, redacted
}

var digits = regexp.MustCompile(`[0-9]+`)

// digest tells whether two failures are the same: the same command ended the same way with the same end of its
// output. Digits are masked first, as durations and times differ on every run.
func (r *checkResult) digest() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%t %d\x00%s", r.Command, r.TimedOut, r.Exit, digits.ReplaceAllString(r.Output, "#")))
	return hex.EncodeToString(sum[:8])
}

// projectRefOf is the reference of the project itself, for what takes an issue's reference only for its project.
func projectRefOf(p config.Project) forge.IssueRef {
	return forge.IssueRef{Forge: p.Forge, Owner: p.Owner, Repo: p.Repo}
}

func checkRecordName(ref forge.IssueRef, name string) string {
	if ref.Kind() == forge.GitLab {
		return filepath.Join("checks", "@gitlab", ref.Owner, ref.Repo, name+".json")
	}
	return filepath.Join("checks", ref.Owner, ref.Repo, name+".json")
}

func (a *Agent) loadCheck(ref forge.IssueRef, name string) (*checkRecord, error) {
	var rec checkRecord
	if err := a.State.ReadJSON(checkRecordName(ref, name), &rec); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return &rec, nil
}

func (a *Agent) saveCheck(ref forge.IssueRef, name string, rec *checkRecord) error {
	return a.State.WriteJSON(checkRecordName(ref, name), rec)
}

// fill gives the free slots away: to the waiting fix runs and the queued issues first, then to the checks that are
// due. Call it with pollMu held.
func (a *Agent) fill(ctx context.Context) {
	a.drain(ctx)
	a.startChecks(ctx)
}

// dueCheck is a check whose time has come, and since when.
type dueCheck struct {
	project config.Project
	check   config.Check
	rec     *checkRecord
	due     time.Time
}

// startChecks writes the results that are still to be reported, and starts the checks that are due while slots are
// free, the longest due first. It comes after drain: every issue that could start has started by then, so that a
// check never goes before one, while an issue its project's limit holds back does not hold back the checks of other
// projects (ADR-085).
func (a *Agent) startChecks(ctx context.Context) {
	var due []dueCheck
	for _, p := range a.projectList() {
		ref := projectRefOf(p)
		for _, c := range p.Checks {
			if ctx.Err() != nil {
				return
			}
			k := checkKey{p.Ref, c.Name}
			if a.checkRunning(k) {
				continue
			}
			rec, err := a.loadCheck(ref, c.Name)
			if err != nil {
				a.checkTrouble(k, fmt.Errorf("read its record: %w", err))
				continue
			}
			if rec.Report != nil {
				a.reportCheck(ctx, p, c.Name)
				continue
			}
			d, err := a.dueSince(ref, p, c, rec)
			if err != nil {
				a.checkTrouble(k, err)
				continue
			}
			if !d.IsZero() {
				due = append(due, dueCheck{project: p, check: c, rec: rec, due: d})
			}
		}
	}
	sort.SliceStable(due, func(i, j int) bool { return due[i].due.Before(due[j].due) })
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		a.launchCheck(d)
	}
}

// dueSince returns the time that made c due, or the zero time when it is not due. A check seen for the first time, or
// with a new schedule, starts counting now: it does not run before its next time. However many times passed since the
// last run, the check is due once.
func (a *Agent) dueSince(ref forge.IssueRef, p config.Project, c config.Check, rec *checkRecord) (time.Time, error) {
	s, err := cron.Parse(c.Schedule)
	if err != nil {
		return time.Time{}, err
	}
	now := a.now()
	if rec.Schedule != c.Schedule || rec.Since.IsZero() {
		rec.Project, rec.Check, rec.Schedule, rec.Since = p.Ref, c.Name, c.Schedule, now
		if err := a.saveCheck(ref, c.Name, rec); err != nil {
			return time.Time{}, fmt.Errorf("save its record: %w", err)
		}
		a.logf("%s: scheduled (%s); next at %s", checkKey{p.Ref, c.Name}, c.Schedule, a.msg.when(s.Next(now.Local())))
		return time.Time{}, nil
	}
	at := s.Next(rec.Since.Local())
	if at.IsZero() || at.After(now) {
		return time.Time{}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if now.Before(a.checkWaits[checkKey{p.Ref, c.Name}]) {
		return time.Time{}, nil
	}
	return at, nil
}

func (a *Agent) checkRunning(k checkKey) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.checks[k] != nil
}

// checkTrouble logs why a check could not go on, once for the same reason.
func (a *Agent) checkTrouble(k checkKey, err error) {
	a.mu.Lock()
	again := a.checkErrs[k] == err.Error()
	a.checkErrs[k] = err.Error()
	a.mu.Unlock()
	if !again {
		a.logf("%s: %v; tried again later", k, err)
	}
}

// launchCheck starts d when a slot is free for its project.
func (a *Agent) launchCheck(d dueCheck) {
	p, k, ref := d.project, checkKey{d.project.Ref, d.check.Name}, projectRefOf(d.project)
	limit := a.projectLimit(ref)
	act := &activeCheck{ref: ref, run: newID()}
	a.mu.Lock()
	if ok, _, _ := a.hasSlot(ref, limit); !ok {
		a.mu.Unlock()
		return // still due at the next poll, or when a run ends
	}
	a.checks[k] = act
	a.wg.Add(1)
	a.mu.Unlock()
	go func() {
		defer a.wg.Done()
		a.runCheck(a.ctx, p, d.check, d.rec, act.run)
		a.mu.Lock()
		delete(a.checks, k)
		a.mu.Unlock()
		if a.ctx.Err() != nil {
			return
		}
		a.pollMu.Lock()
		defer a.pollMu.Unlock()
		a.fill(a.ctx) // writes the result, too
		a.retune()
	}()
}

// runCheck runs c and keeps its result in rec, to be reported. A check stopped with the agent has no result: it is
// still due when the agent starts again.
func (a *Agent) runCheck(ctx context.Context, p config.Project, c config.Check, rec *checkRecord, run string) {
	ref, k := projectRefOf(p), checkKey{p.Ref, c.Name}
	started := a.now()
	rec.Run, rec.State, rec.Started, rec.Ended = run, "running", started.UTC(), time.Time{}
	if err := a.saveCheck(ref, c.Name, rec); err != nil {
		// Without a record the check would be due again at once, however it went.
		a.holdCheck(k)
		a.checkTrouble(k, fmt.Errorf("save its record: %w", err))
		return
	}
	a.logf("%s: run %s started", k, run)
	a.Audit.Log("check.started", map[string]any{"project": p.Ref, "check": c.Name, "run": run})
	res, err := a.runCommands(ctx, p, c, run)
	rec.Ended = a.now().UTC()
	switch {
	case ctx.Err() != nil:
		rec.State = "canceled"
		a.logf("%s: run %s stopped; it runs again when the agent starts", k, run)
		a.Audit.Log("check.canceled", map[string]any{"project": p.Ref, "check": c.Name, "run": run})
	case err != nil:
		// Not a result of the check: nothing goes to the forge.
		rec.State = "unprepared"
		a.holdCheck(k)
		a.checkTrouble(k, fmt.Errorf("prepare the worktree: %s", workspace.Redact(err.Error())))
		a.Audit.Log("check.unprepared", map[string]any{"project": p.Ref, "check": c.Name, "run": run})
	default:
		rec.State, rec.Result, rec.Since = "finished", marker.CheckPassed, started
		if res.Failed {
			rec.Result = marker.CheckFailed
		}
		rec.Output, rec.Report = res.Output, res
		a.logf("%s: run %s %s", k, run, rec.Result)
		a.Audit.Log("check.finished", map[string]any{"project": p.Ref, "check": c.Name, "run": run, "commit": res.Commit,
			"result": rec.Result, "command": res.Command, "exit": res.Exit, "timeout": res.TimedOut, "ms": rec.Ended.Sub(rec.Started).Milliseconds()})
	}
	if err := a.saveCheck(ref, c.Name, rec); err != nil {
		a.holdCheck(k)
		a.checkTrouble(k, fmt.Errorf("save its record: %w", err))
	}
}

// holdCheck keeps a check from starting for checkRetry.
func (a *Agent) holdCheck(k checkKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checkWaits[k] = a.now().Add(checkRetry)
}

// runCommands runs the project's setup command, then the commands of c, in the check's worktree at the tip of the base
// branch, until one fails. They run outside any sandbox with the environment of the verify command: no forge token.
// agent.timeout bounds them all together. An error means the worktree could not be prepared.
func (a *Agent) runCommands(ctx context.Context, p config.Project, c config.Check, run string) (*checkResult, error) {
	sp := a.spaceOf(p, projectRefOf(p))
	sp.Check = c.Name
	dir, err := sp.PrepareCheck(ctx)
	if err != nil {
		return nil, err
	}
	res := &checkResult{Run: run}
	if res.Commit, err = sp.Head(ctx); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(a.runDir(run), 0o700); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(a.runDir(run), "check.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	var cmds []string
	if s := strings.TrimSpace(p.SetupCommand); s != "" {
		cmds = append(cmds, s)
	}
	cmds = append(cmds, c.Commands...)
	env := claudecode.WithGoCache(claudecode.Env(a.Env, "subscription"), goCacheDir(a.Env))
	tctx, cancel := context.WithTimeout(ctx, a.Config.Agent.Timeout)
	defer cancel()
	for _, cmd := range cmds {
		out, err := a.shell(tctx, dir, env, cmd)
		fmt.Fprintf(log, "$ %s\n%s\n", cmd, out)
		if err == nil {
			continue
		}
		res.Failed, res.Command, res.Exit = true, cmd, -1
		res.TimedOut = errors.Is(tctx.Err(), context.DeadlineExceeded)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			res.Exit = exit.ExitCode()
		}
		res.Output = tail(workspace.Redact(out))
		break
	}
	return res, nil
}

// reportCheck writes the kept result of a check to the forge. A failure to write keeps it for the next poll. Call it
// with pollMu held.
func (a *Agent) reportCheck(ctx context.Context, p config.Project, name string) {
	ref, k := projectRefOf(p), checkKey{p.Ref, name}
	rec, err := a.loadCheck(ref, name)
	if err != nil || rec.Report == nil || a.limited(ref) {
		return
	}
	err = a.writeCheck(ctx, p, name, rec)
	switch {
	case ctx.Err() != nil, a.noteLimit(ref, err):
		return
	case err != nil:
		a.checkTrouble(k, fmt.Errorf("write run %s to the forge: %w", rec.Report.Run, err))
		return
	}
	rec.Report = nil
	if err := a.saveCheck(ref, name, rec); err != nil {
		a.checkTrouble(k, fmt.Errorf("save its record: %w", err)) // the marker keeps the result from being posted twice
		return
	}
	a.mu.Lock()
	delete(a.checkErrs, k)
	a.mu.Unlock()
}

// writeCheck opens the check's issue when it failed and none is open, comments when it fails in another way than last
// time or passes again, and otherwise writes nothing. It notifies what it writes. An issue of a check that passes it
// closes, unless a run was started on it (ADR-087).
func (a *Agent) writeCheck(ctx context.Context, p config.Project, name string, rec *checkRecord) error {
	res, f := rec.Report, a.routeOf(p).Forge
	start, over := a.autoStart(p, name, rec)
	is, last, err := a.checkIssue(ctx, p, name, rec.Issue)
	if err != nil {
		return err
	}
	if is != nil {
		rec.Issue = is.Ref.Number
		if last.Run == res.Run {
			// Written before the record was. A start the record lost with it is noted again, or the label the check
			// put would not count.
			if start != "" && rec.StartedOn != is.Ref.Number && slices.Contains(is.Labels, start) {
				a.noteStart(p, name, rec, is.Ref, start)
			}
			a.closeCheck(ctx, p, name, is, rec)
			return nil
		}
	}
	m := marker.Marker{Host: a.Config.Host.Name, Run: res.Run, State: marker.Checked, Reason: marker.CheckPassed, At: a.now(), Check: name}
	if res.Failed {
		m.Reason, m.Digest = marker.CheckFailed, res.digest()
	}
	var ref forge.IssueRef
	var url string
	switch {
	case is == nil && !res.Failed:
		return nil
	case is == nil:
		opener, ok := f.(forge.Issues)
		if !ok {
			return errors.New("this forge cannot open issues")
		}
		if _, err := labels.EnsureCheck(ctx, f, p.Owner, p.Repo, a.Config.Labels); err != nil {
			return fmt.Errorf("create the label %s: %w", a.Config.Labels.Check, err)
		}
		body := a.checkText(p, res) + "\n\n" + a.startNote(start, over) + " " + a.msg.checkData + "\n\n" + m.Format() + "\n"
		a.checkComment(projectRefOf(p), res.Run, "issue.md", body)
		with := []string{a.Config.Labels.Check}
		if start != "" {
			with = append(with, start)
		}
		s, err := opener.CreateIssue(ctx, p.Owner, p.Repo, fmt.Sprintf(a.msg.checkTitle, name), body, with)
		if err != nil {
			return fmt.Errorf("open the issue: %w", err)
		}
		ref, url, rec.Issue = s.Ref, s.URL, s.Ref.Number
		a.Audit.Log("check.issue_opened", map[string]any{"issue": ref.String(), "check": name, "run": res.Run})
		if start != "" {
			a.noteStart(p, name, rec, ref, start)
			// Saved now: an agent stopped before the report is done must still know the label as its own.
			if err := a.saveCheck(projectRefOf(p), name, rec); err != nil {
				a.checkTrouble(checkKey{p.Ref, name}, fmt.Errorf("save its record: %w", err))
			}
		}
	case m.Reason == last.Reason && m.Digest == last.Digest:
		// Nothing new to say. An issue left open after the check passed is closed here: one from before the agent
		// closed them, or one whose close failed.
		a.closeCheck(ctx, p, name, is, rec)
		return nil
	default:
		text := a.checkText(p, res)
		switch {
		case !res.Failed:
			text = fmt.Sprintf(a.msg.checkPassed, name, short(res.Commit)) + " " + a.passedNote(is)
		case a.started(is):
			// A run was started on the issue: the new failure is for it, or for the person, to take up.
		case start != "":
			// The labels are read again, as SetLabels replaces them all: a label a person added meanwhile stays, and
			// a start label of theirs wins.
			now, _, err := f.Thread(ctx, is.Ref)
			if err != nil {
				return fmt.Errorf("read %s again: %w", is.Ref, err)
			}
			if now.State != "open" || a.started(now) {
				break
			}
			// The label goes before the comment: when the comment fails and is posted again, the issue counts as
			// started, and no second run starts.
			if err := f.SetLabels(ctx, is.Ref, append(slices.Clone(now.Labels), start)); err != nil {
				return fmt.Errorf("add the label %s: %w", start, err)
			}
			a.noteStart(p, name, rec, is.Ref, start)
			// Saved now: were the comment to fail, the record would not be written, and the label would not count.
			if err := a.saveCheck(projectRefOf(p), name, rec); err != nil {
				return fmt.Errorf("save its record: %w", err)
			}
			text += "\n\n" + a.startNote(start, false)
		case over:
			text += "\n\n" + a.startNote("", true)
		}
		a.checkComment(is.Ref, res.Run, "comment.md", text)
		c, err := f.PostComment(ctx, is.Ref, text+"\n\n"+m.Format()+"\n")
		if err != nil {
			return fmt.Errorf("post comment: %w", err)
		}
		ref, url = is.Ref, is.URL
		a.Audit.Log("comment.posted", map[string]any{"issue": ref.String(), "run": res.Run, "comment": c.ID, "state": m.State, "reason": m.Reason})
	}
	a.logf("%s: run %s written to %s", checkKey{p.Ref, name}, res.Run, ref)
	if a.Notifier != nil {
		text := notify.Check{Project: p.Ref, Name: name, Passed: !res.Failed, IssueURL: url}.Text(a.Config.Comments.Language)
		if err := a.Notifier.Send(ctx, text); err != nil {
			a.Audit.Log("notify.failed", map[string]any{"issue": ref.String(), "kind": m.State, "reason": err.Error()})
			a.logf("%s: the notification could not be sent: %v", ref, err)
		}
	}
	if is != nil {
		a.closeCheck(ctx, p, name, is, rec)
	}
	return nil
}

// weekOfStarts is the time over which max_starts_per_week counts.
const weekOfStarts = 7 * 24 * time.Hour

// autoStart returns the start label the check name puts on its issue when it fails (on_failure), or "" when it starts
// nothing by itself. over reports that it would start a run but has started max_starts_per_week of them within a
// week: a fix that makes the check fail anew must not start fix after fix (ADR-088).
func (a *Agent) autoStart(p config.Project, name string, rec *checkRecord) (label string, over bool) {
	if rec.Report == nil || !rec.Report.Failed {
		return "", false
	}
	for _, c := range p.Checks {
		if c.Name != name {
			continue
		}
		label = c.StartLabel(a.Config.Labels)
		if label == "" {
			return "", false
		}
		since := a.now().Add(-weekOfStarts)
		rec.Starts = slices.DeleteFunc(rec.Starts, func(t time.Time) bool { return t.Before(since) })
		if len(rec.Starts) >= c.StartLimit() {
			return "", true
		}
		return label, false
	}
	return "", false
}

// noteStart records that the check put the start label on ref by itself.
func (a *Agent) noteStart(p config.Project, name string, rec *checkRecord, ref forge.IssueRef, label string) {
	rec.Starts, rec.StartedOn = append(rec.Starts, a.now().UTC()), ref.Number
	a.logf("%s: put %s on %s by itself (on_failure); %d of its starts in the last week", checkKey{p.Ref, name}, label, ref, len(rec.Starts))
	a.Audit.Log("check.auto_started", map[string]any{"issue": ref.String(), "check": name, "run": rec.Report.Run, "label": label, "starts": len(rec.Starts)})
}

// startNote says in the check's issue how a run starts on it: by the label the agent put, or by one a person adds,
// with the reason when the weekly limit kept the agent from putting it.
func (a *Agent) startNote(label string, over bool) string {
	switch {
	case label != "":
		return fmt.Sprintf(a.msg.checkAuto, label)
	case over:
		return a.msg.checkAutoOver + " " + fmt.Sprintf(a.msg.checkHint, a.Config.Labels.Ready)
	}
	return fmt.Sprintf(a.msg.checkHint, a.Config.Labels.Ready)
}

// autoStarted reports whether the start label st on the issue is one a scheduled check of p put by itself: the issue
// is that check's, the check still has on_failure for that label, and this host recorded the start. Call it only for
// a label the agent's account added.
func (a *Agent) autoStarted(p config.Project, is *forge.Issue, st string) bool {
	name := a.judgeOf(is.Ref).CheckIssue(is)
	if name == "" {
		return false
	}
	for _, c := range p.Checks {
		if c.Name == name && c.StartLabel(a.Config.Labels) == st {
			rec, err := a.loadCheck(projectRefOf(p), name)
			return err == nil && rec.StartedOn == is.Ref.Number
		}
	}
	return false
}

// started reports whether a run was started on the issue: it carries a state label. Its plan, question or change
// request is for the person who asked for the run to settle.
func (a *Agent) started(is *forge.Issue) bool {
	return labels.StateOf(is.Labels, a.Config.Labels) != ""
}

// passedNote is what the comment of a check that passes again says of the issue: that the agent closes it, or why not.
func (a *Agent) passedNote(is *forge.Issue) string {
	if _, ok := a.forgeOf(is.Ref).(forge.Closer); ok && !a.started(is) {
		return a.msg.checkClosed
	}
	return a.msg.checkKept
}

// closeCheck closes the issue of the check name when its kept result passed, unless a run was started on the issue.
// It settles an issue once for each time the check passes again: an issue it left open for its run, and one that a
// person opened again, stay open until the check fails and passes anew. A close the forge refuses is no error of the
// report, which would hold the check back: the next pass tries again.
func (a *Agent) closeCheck(ctx context.Context, p config.Project, name string, is *forge.Issue, rec *checkRecord) {
	res, k := rec.Report, checkKey{p.Ref, name}
	if res.Failed {
		rec.Settled = 0
		return
	}
	f, ok := a.forgeOf(is.Ref).(forge.Closer)
	if rec.Settled == is.Ref.Number || !ok {
		return
	}
	// The labels are read again: the comment and the notification took time, and a person may have asked for a run.
	now, _, err := a.forgeOf(is.Ref).Thread(ctx, is.Ref)
	switch {
	case err != nil:
		a.checkTrouble(k, fmt.Errorf("close %s: read it again: %w", is.Ref, err))
		return
	case now.State != "open":
	case a.started(now):
		a.logf("%s: run %s passes; left %s open, as a run was started on it", k, res.Run, is.Ref)
	default:
		if err := f.CloseIssue(ctx, is.Ref); err != nil {
			a.checkTrouble(k, fmt.Errorf("close %s: %w", is.Ref, err))
			return
		}
		a.logf("%s: run %s passes; closed %s", k, res.Run, is.Ref)
		a.Audit.Log("check.issue_closed", map[string]any{"issue": is.Ref.String(), "check": name, "run": res.Run})
	}
	rec.Settled = is.Ref.Number
}

// checkIssue returns the open issue of the check and the marker of the check's last word there, or nil. known is the
// issue the check wrote to last: a search may not list an issue just opened yet.
func (a *Agent) checkIssue(ctx context.Context, p config.Project, name string, known int) (*forge.Issue, *marker.Marker, error) {
	f, project := a.routeOf(p).Forge, projectRefOf(p)
	found, err := f.SearchOpenIssuesWithLabel(ctx, forge.Projects(p.FullName()), a.Config.Labels.Check)
	if err != nil {
		return nil, nil, err
	}
	var nums []int
	for _, s := range found {
		if inProject(s.Ref, p) && s.Ref.Number != known {
			nums = append(nums, s.Ref.Number)
		}
	}
	sort.Ints(nums)
	if known != 0 {
		nums = append([]int{known}, nums...)
	}
	for _, n := range nums {
		ref := project
		ref.Number = n
		is, comments, err := f.Thread(ctx, ref)
		if errors.Is(err, forge.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		j := a.judgeOf(ref)
		if is.State != "open" || j.CheckIssue(is) != name {
			continue
		}
		last, _ := marker.CheckOf(is.Body)
		for _, c := range comments {
			if m, ok := marker.CheckOf(c.Body); ok && c.Author.ID == j.AgentIDOf(ref) && m.Check == name {
				last = m
			}
		}
		return is, last, nil
	}
	return nil, nil, nil
}

// checkText describes a failure. In a public repository it names only the command and how it ended: the output may
// show a weakness nobody fixed yet, so it stays on the host (ADR-085).
func (a *Agent) checkText(p config.Project, res *checkResult) string {
	how := fmt.Sprintf(a.msg.checkExit, res.Exit)
	if res.TimedOut {
		how = fmt.Sprintf(a.msg.checkTimeout, a.Config.Agent.Timeout)
	}
	cmd := workspace.Redact(strings.Join(strings.Fields(strings.ReplaceAll(res.Command, "`", "'")), " "))
	text := fmt.Sprintf(a.msg.checkFailed, p.BaseBranch, short(res.Commit), cmd, how)
	switch {
	case !a.isPrivate(p.Ref):
		return text + "\n\n" + fmt.Sprintf(a.msg.checkPublic, a.Config.Host.Name, res.Run)
	case workspace.HasSecret(res.Output):
		return text + "\n\n" + fmt.Sprintf(a.msg.withheld, res.Run)
	case strings.TrimSpace(res.Output) == "":
		return text + "\n\n" + a.msg.checkNoOutput
	}
	return text + "\n\n" + a.msg.checkOutput + "\n\n```\n" + res.Output + "\n```"
}

func short(sha string) string { return sha[:min(len(sha), 12)] }

// checkData is what a run on the issue of the check name gets of it, as data: the issue's body, what the check wrote
// since, and, from a public repository, the output this host kept back.
func (a *Agent) checkData(p config.Project, name string, is *forge.Issue, comments []forge.Comment) string {
	parts := []string{is.Body}
	for _, c := range comments {
		if a.isCheckPost(is.Ref, c) {
			parts = append(parts, c.Body)
		}
	}
	if !a.isPrivate(p.Ref) {
		if rec, err := a.loadCheck(projectRefOf(p), name); err == nil && rec.Output != "" {
			parts = append(parts, "The end of the output of the last failure:\n\n"+rec.Output)
		}
	}
	return strings.Join(parts, "\n\n---\n\n")
}

// isCheckPost reports whether a scheduled check wrote c.
func (a *Agent) isCheckPost(ref forge.IssueRef, c forge.Comment) bool {
	_, ok := marker.CheckOf(c.Body)
	return ok && c.Author.ID == a.judgeOf(ref).AgentIDOf(ref)
}
