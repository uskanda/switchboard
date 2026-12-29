package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/uskanda/switchboard/internal/claudecode"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/instructions"
	"github.com/uskanda/switchboard/internal/labels"
	"github.com/uskanda/switchboard/internal/permissions"
	"github.com/uskanda/switchboard/internal/prompt"
	"github.com/uskanda/switchboard/internal/trust"
	"github.com/uskanda/switchboard/internal/workspace"
)

// Schema is the JSON schema of the declaration that ends a run.
const Schema = `{"type":"object","additionalProperties":false,"required":["status","summary"],` +
	`"properties":{"status":{"type":"string","enum":["waiting","done"]},` +
	`"summary":{"type":"string"},"question":{"type":"string"}}}`

// Declaration is how a run ends, as claude declared it.
type Declaration struct {
	Status   string `json:"status"`
	Summary  string `json:"summary"`
	Question string `json:"question,omitempty"`
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// structured returns the structured output of res, or says why the run ended abnormally.
func structured(res *claudecode.Result) ([]byte, string) {
	switch {
	case !res.HasResult:
		return nil, fmt.Sprintf("no result message (exit code %d)", res.ExitCode)
	case res.IsError:
		return nil, res.Subtype
	case res.ExitCode != 0:
		return nil, fmt.Sprintf("exit code %d", res.ExitCode)
	case res.Structured == nil:
		return nil, "no structured output"
	}
	return res.Structured, ""
}

// declaration reads the declaration from res, or says why the run ended abnormally.
func declaration(res *claudecode.Result) (*Declaration, string) {
	raw, problem := structured(res)
	if problem != "" {
		return nil, problem
	}
	var d Declaration
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, "the structured output does not match the schema: " + err.Error()
	}
	if d.Status != "waiting" && d.Status != "done" {
		return nil, fmt.Sprintf("the structured output has the status %q", d.Status)
	}
	if strings.TrimSpace(d.Summary) == "" {
		return nil, "the structured output has no summary"
	}
	return &d, ""
}

// settings are what a run may do without asking. A run may merge, to resolve a conflict with the base (ADR-042) or
// take in origin's issue branch after a refused push; no run may rebase. extra are the user's added allow rules
// (agent.allow_tools_extra, then the project's), each taken once; the deny rules still win over them (V42). The deny
// rules are not a boundary (Phase 0, V5); keeping the forge token away from claude is.
func settings(verifyCommand string, extra ...[]string) claudecode.Settings {
	base := baseAllow(verifyCommand)
	var unsandboxed []string
	if v := strings.Join(strings.Fields(verifyCommand), " "); v != "" {
		unsandboxed = append(unsandboxed, v)
	}
	return claudecode.Settings{
		Allow:       append(base, extraAllow(base, extra...)...),
		Deny:        append(claudecode.Commands("git push", "git rebase", "gh"), "WebFetch"),
		Unsandboxed: append(unsandboxed, gitUnsandboxed...),
	}
}

// gitUnsandboxed lets git run outside the sandbox: a worktree's .git points into the clone's .git/worktrees/,
// which lies outside the worktree, so that git commit cannot write from inside. The verify command of a run that
// writes files also runs outside, whole, so that another target of the same tool (make deploy) stays inside; the
// verify command may need what the sandbox withholds, such as unix sockets.
var gitUnsandboxed = []string{"git", "git *"}

// credentials are the paths under the home directory that the commands in the sandbox may not read.
var credentials = []string{
	".ssh", ".gnupg", ".git-credentials", ".netrc",
	".config/gh", ".config/glab-cli",
	".aws", ".kube", ".docker/config.json",
}

// denyRead returns the paths the commands of a run in worktree may not read: the credentials under home, the
// directory of the configuration file, and every entry of the state directory but the worktrees. Only paths that
// exist are listed, since the sandbox may leave an empty file at a path it hides (V46, V52). A path that holds the
// worktree is left out.
func denyRead(home, configPath, stateDir, worktree string) []string {
	var paths []string
	if home != "" {
		for _, c := range credentials {
			paths = append(paths, filepath.Join(home, c))
		}
	}
	if configPath != "" {
		if abs, err := filepath.Abs(configPath); err == nil {
			paths = append(paths, filepath.Dir(abs))
		}
	}
	if entries, err := os.ReadDir(stateDir); err == nil {
		for _, e := range entries {
			if e.Name() != "worktrees" {
				paths = append(paths, filepath.Join(stateDir, e.Name()))
			}
		}
	}
	out := []string{}
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil || within(worktree, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// within reports whether path is dir or lies under it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// homeOf returns HOME from env, the environment claude is started from, or this process's home directory.
func homeOf(env []string) string {
	if env == nil {
		env = os.Environ()
	}
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			return v
		}
	}
	h, _ := os.UserHomeDir()
	return h
}

// goCacheDir is the runs' Go build cache: switchboard/go-build under $XDG_CACHE_HOME of env, else under
// $HOME/.cache. It is one for every project and apart from the user's own build cache (ADR-073).
func goCacheDir(env []string) string {
	if env == nil {
		env = os.Environ()
	}
	base := ""
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, "XDG_CACHE_HOME="); ok {
			base = v
			break
		}
	}
	if !filepath.IsAbs(base) {
		home := homeOf(env)
		if home == "" {
			return ""
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "switchboard", "go-build")
}

// runTools are the tools every run that writes files gets; planTools those of a plan run. A tool the session lacks
// cannot be called, whatever the allow rules say, and every tool left out shortens the system prompt.
var (
	runTools  = []string{"Bash", "Read", "Edit", "Write", "Glob", "Grep", "WebSearch"}
	planTools = []string{"Bash", "Read", "Glob", "Grep", "WebSearch"}
)

// tools returns base followed by the tool names of the extra allow rules (Bash for "Bash(openspec *)"), each once.
func tools(base []string, extra ...[]string) []string {
	out := slices.Clone(base)
	for _, rules := range extra {
		for _, r := range rules {
			if name := claudecode.ToolName(r); name != "" && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// modelKind is the kind of run whose model and effort level a run of kind k uses.
func modelKind(k runKind) config.RunKind {
	switch k {
	case planRun:
		return config.PlanRun
	case fixRun:
		return config.FixRun
	}
	return config.ImplementRun
}

// gitRead are the git commands that only look at the repository, which every run may use; gitWorktree those that
// change the worktree alone, which a run that writes files may use. git runs outside the sandbox (gitUnsandboxed),
// so that a git command not listed is refused: fetch, checkout, switch, reset, branch and config are not, nor is
// git -c, which could run any program (add-permission-grants).
var (
	gitRead = []string{
		"git ls-tree", "git ls-files", "git show", "git cat-file", "git merge-base", "git rev-parse", "git rev-list",
		"git blame", "git grep", "git shortlog", "git describe",
	}
	gitWorktree = []string{"git mv", "git rm", "git restore", "git stash"}
)

// baseAllow are the allow rules every run that writes files gets.
func baseAllow(verifyCommand string) []string {
	allow := []string{"Read", "Edit", "Write", "Glob", "Grep", "WebSearch"}
	allow = append(allow, claudecode.Commands("git status", "git diff", "git log", "git add", "git commit", "git merge")...)
	allow = append(allow, claudecode.Commands(gitRead...)...)
	allow = append(allow, claudecode.Commands(gitWorktree...)...)
	if f := strings.Fields(verifyCommand); len(f) > 0 {
		allow = append(allow, claudecode.Commands(f[0])...)
	}
	return allow
}

// extraAllow returns the rules of extra that settings adds after base, in order: trimmed, each taken once, and none
// that base already has. It is never nil, so that the audit log records an empty list.
func extraAllow(base []string, extra ...[]string) []string {
	added := []string{}
	for _, rules := range extra {
		for _, r := range rules {
			if r = strings.TrimSpace(r); !slices.Contains(base, r) && !slices.Contains(added, r) {
				added = append(added, r)
			}
		}
	}
	return added
}

func (a *Agent) space(pl *plan) *workspace.Space {
	p, ref := pl.project, pl.issue.Ref
	return a.spaceOf(p, ref)
}

// spaceOf is the worktree of ref. GitHub keeps the Phase 1 place; GitLab's sit under "@gitlab", which no GitHub
// owner can be, and push with the user name GitLab expects for a token.
func (a *Agent) spaceOf(p config.Project, ref forge.IssueRef) *workspace.Space {
	root := filepath.Join(a.State.Path, "worktrees", ref.Owner, ref.Repo)
	user := ""
	if ref.Kind() == forge.GitLab {
		root = filepath.Join(a.State.Path, "worktrees", "@gitlab", ref.Owner, ref.Repo)
		user = "oauth2"
	}
	return &workspace.Space{
		Repo: p.Path, Root: root, Base: p.BaseBranch, Number: ref.Number, Env: a.Env,
		Token: a.route(ref).GitToken, TokenUser: user,
	}
}

// execute runs pl and writes the outcome back. It returns the state written ("waiting", "done"), or "" when the run
// was canceled or the write-back failed.
func (a *Agent) execute(ctx context.Context, pl *plan, act *active) string {
	ref := pl.issue.Ref
	rec := record{Issue: ref.String(), Run: act.run, Session: newUUID(), State: "running", Started: act.started, Ack: pl.ack()}
	a.saveRecord(ref, rec)
	o := a.work(ctx, pl, rec)
	for o != nil && (o.next != nil || o.skip != "") {
		if o.skip != "" {
			o = a.skipAgain(ctx, pl, act, &rec, o)
		} else {
			o = a.fixAgain(ctx, pl, act, &rec, o)
		}
	}
	if o == nil {
		rec.State, rec.Ended = "canceled", time.Now().UTC()
		a.saveRecord(ref, rec)
		a.Audit.Log("run.canceled", map[string]any{"issue": ref.String(), "run": rec.Run})
		if a.ctx.Err() == nil {
			if _, comments, err := a.forgeOf(ref).Thread(a.ctx, ref); err == nil {
				a.dropProgress(a.ctx, ref, rec.Run, comments)
			}
		}
		a.logf("%s: run %s stopped without writing back", ref, rec.Run)
		return ""
	}
	if err := a.writeBack(a.ctx, ref, o); err != nil {
		if a.ctx.Err() != nil {
			a.logf("%s: write back run %s: %v; it is finished when the agent starts again", ref, rec.Run, err)
			return ""
		}
		a.keepWriteBack(ref, &pendingWriteBack{project: pl.project, o: o}, rec, err)
		a.retune() // tried again within poll_interval, also while the loop waits for reconcile_interval
		return ""
	}
	a.ended(pl.project, ref, rec, o)
	return o.State
}

// ended records a run whose outcome was written back.
func (a *Agent) ended(p config.Project, ref forge.IssueRef, rec record, o *outcome) {
	if ref.Kind() == forge.GitLab {
		a.keepNotes(a.ctx, p, ref)
	}
	rec.State, rec.Ended, rec.Result = "finished", time.Now().UTC(), o.result()
	a.saveRecord(ref, rec)
	_ = a.State.WriteJSON("last.json", rec)
	a.logf("%s: run %s ended: %s", ref, rec.Run, rec.Result)
	if o.State == "done" && o.SHA != "" && o.CR != 0 {
		a.startWatch(p, ref, o.SHA, o.CR, a.now())
	}
}

// implements reports whether pl implements the issue: a direct run or the run of an approved plan. Only these get the
// implement instructions and the screenshot rules (ADR-051).
func (pl *plan) implements() bool {
	return pl.kind == directRun || pl.kind == approvedRun || pl.kind == skippedRun
}

// work prepares the worktree, runs claude and judges the result. It returns nil when the run was canceled.
func (a *Agent) work(ctx context.Context, pl *plan, rec record) (o *outcome) {
	p, is := pl.project, pl.issue
	o = &outcome{Run: rec.Run, Session: rec.Session, Ack: rec.Ack, msg: a.msg}
	if pl.kind == conflictRun {
		var starts []string
		for _, l := range is.Labels {
			if labels.IsStart(l, a.Config.Labels) {
				starts = append(starts, "`"+l+"`")
			}
		}
		return o.fail(fmt.Sprintf(a.msg.multipleStarts, strings.Join(starts, ", ")))
	}
	sp := a.space(pl)
	dir, err := sp.Prepare(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return o.fail(fmt.Sprintf(a.msg.prepare, err))
	}
	if err := sp.CheckClaudeConfig(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return o.verify(fmt.Sprintf(a.msg.configChanged, err))
	}
	if cmd := strings.TrimSpace(p.SetupCommand); cmd != "" {
		why, canceled := a.setup(ctx, sp, is.Ref, rec.Run, cmd)
		if canceled {
			return nil
		}
		if why != "" {
			return o.fail(why)
		}
	}
	if pl.implements() {
		if err := sp.PrepareScreenshots(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return o.fail(fmt.Sprintf(a.msg.prepare, err))
		}
		// The images of a run that does not end done are not attached; those of a run handed to a fix run of a
		// refused push are, when the fix run ends done.
		defer func() {
			if o != nil && o.State != "done" && o.next == nil {
				_ = sp.ClearScreenshots()
			}
		}()
	}
	include := p.IncludeUntrusted && a.isPrivate(p.Ref)
	in := prompt.Input{Ref: is.Ref, Title: is.Title, Body: is.Body, IncludeUntrusted: include, Nonce: newID(),
		Resumed: pl.resumeNote != 0 && isPause(pl.resumeReason) && pl.kind != planRun}
	check := a.judgeOf(is.Ref).CheckIssue(is)
	if check != "" {
		// The issue of a scheduled check holds output of commands: the body becomes a fixed text, and what the check
		// wrote goes in as data (ADR-085).
		in.Body, in.Check = prompt.CheckBody(check, !a.isPrivate(p.Ref)), a.checkData(p, check, is, pl.comments)
	}
	// The note of the review run on the latest done is another run's reading of the change: it goes in fenced, as
	// data, and no review note is shown as a post of the agent (ADR-089).
	in.Review = pl.reviewOfLastDone()
	for i, c := range pl.comments {
		if a.isCheckPost(is.Ref, c) || pl.isReviewNote(i) {
			continue
		}
		var k prompt.Kind
		switch pl.kinds[i] {
		case trust.Instruction:
			k = prompt.Trusted
		case trust.AgentPost:
			k = prompt.Previous
		default:
			k = prompt.Untrusted
		}
		in.Comments = append(in.Comments, prompt.Comment{Kind: k, ID: c.ID, Author: c.Author.Login, Body: c.Body})
	}
	lang, word := a.Config.Comments.Language, a.Config.Plan.ApproveWord
	base := baseAllow(p.VerifyCommand)
	// A run that writes files also gets the rules granted from the web inbox; a plan run does not (below).
	writing := append([][]string{a.Config.Agent.AllowToolsExtra, p.AllowToolsExtra}, a.grants(p, is.Ref)...)
	added := extraAllow(base, writing...)
	req := claudecode.Request{
		Binary: a.Config.Claude.Binary, Dir: dir, RunDir: a.runDir(rec.Run), SessionID: rec.Session,
		SystemPrompt: prompt.System(lang, p.BaseBranch), Settings: settings(p.VerifyCommand, writing...), MaxTurns: a.Config.Agent.MaxTurns,
		Schema: Schema, Auth: a.Config.Claude.Auth, Timeout: a.Config.Agent.Timeout,
		IntGrace: a.IntGrace, TermGrace: a.TermGrace, Env: a.Env,
		Tools: tools(runTools, writing...),
	}
	m := a.Config.Agent.ModelFor(modelKind(pl.kind))
	req.Model, req.Effort = m.Model, m.Effort
	head := ""
	var used, impl instructions.Loaded
	var images prompt.PlanImages
	imagesOn := false
	switch pl.kind {
	case planRun:
		in.Task = prompt.PlanTask
		used = a.loadInstructions(instructions.Plan, p)
		images, imagesOn = a.planImagesOf(is.Ref, p.PlanPrototype)
		shotCmd, imageDir := "", ""
		if imagesOn {
			shotCmd, imageDir = images.Shot, filepath.Join(dir, workspace.PlanImageDir)
		}
		extra := [][]string{a.Config.Agent.AllowToolsExtra, p.AllowToolsExtra}
		fetch := a.Config.Agent.PlanWebFetchFor(p)
		added = extraAllow(planSettings(p.PlanPrototype, fetch, shotCmd, imageDir).Allow, extra...)
		req.SystemPrompt, req.Settings, req.Schema = prompt.PlanSystem(lang, p.BaseBranch, word, used.Text), planSettings(p.PlanPrototype, fetch, shotCmd, imageDir, extra...), PlanSchema
		if pl.skippable {
			req.SystemPrompt, req.Schema = prompt.PlanSkipSystem(lang, p.BaseBranch, word, used.Text, pl.aligned), PlanSkipSchema
			if pl.aligned {
				req.Schema = PlanAlignedSchema
			}
		}
		if fetch {
			req.SystemPrompt = prompt.WithWebFetch(req.SystemPrompt)
		}
		req.Tools = planToolsFor(p.PlanPrototype, imagesOn, fetch, extra...)
		if imagesOn {
			req.SystemPrompt = prompt.WithPlanImages(req.SystemPrompt, images)
			if err := sp.PreparePlanImages(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return o.fail(fmt.Sprintf(a.msg.prepare, err))
			}
		}
		if head, err = sp.Head(ctx); err != nil {
			return o.fail(fmt.Sprintf(a.msg.prepare, err))
		}
	case approvedRun:
		req.SystemPrompt = prompt.ApprovedSystem(lang, p.BaseBranch, pl.planID, pl.okID)
	case skippedRun:
		req.SystemPrompt = prompt.SkippedSystem(lang, p.BaseBranch, pl.planID)
	case fixRun:
		in.Task, in.Failure = prompt.FixTask, pl.fix.report
		if pl.fix.cause == prompt.FixReview {
			in.Task = prompt.ReviewFixTask // what to fix is in the fenced review
		}
		req.SystemPrompt = prompt.FixSystem(lang, p.BaseBranch, pl.fix.cause)
	}
	if pl.kind != planRun {
		used = a.loadInstructions(instructions.Run, p)
		extra := used.Text
		if pl.implements() {
			impl = a.loadInstructions(instructions.Implement, p)
			extra = strings.TrimSpace(extra + "\n\n" + impl.Text)
			req.SystemPrompt = prompt.WithScreenshots(req.SystemPrompt)
		}
		req.SystemPrompt = prompt.WithSandbox(req.SystemPrompt, p.VerifyCommand)
		req.SystemPrompt = prompt.WithSetup(req.SystemPrompt, p.SetupCommand)
		req.SystemPrompt = prompt.WithUserInstructions(req.SystemPrompt, extra)
	}
	if pl.kind == planRun {
		req.SystemPrompt = prompt.WithSetup(req.SystemPrompt, p.SetupCommand)
		req.ResumeFrom = a.resumeFrom(pl, launchOf(req, head))
		in.Continued = req.ResumeFrom != ""
	}
	req.Prompt = prompt.Build(in)
	// The run's directory is made first, so that the runs are hidden from the first run on.
	if err := os.MkdirAll(req.RunDir, 0o700); err != nil {
		return o.fail(fmt.Sprintf(a.msg.prepare, err))
	}
	req.Settings.DenyRead = denyRead(homeOf(a.Env), a.Config.Path, a.State.Path, dir)
	if cache := goCacheDir(a.Env); cache != "" {
		if err := os.MkdirAll(cache, 0o700); err != nil {
			return o.fail(fmt.Sprintf(a.msg.prepare, err))
		}
		req.Settings.AllowWrite, req.GoCache = []string{cache}, cache
	}
	if err := a.checkSandbox(ctx); err != nil {
		return o.fail(fmt.Sprintf(a.msg.sandbox, err))
	}
	if err := a.writeLaunch(req.RunDir, launchOf(req, head)); err != nil {
		return o.fail(fmt.Sprintf(a.msg.prepare, err))
	}
	a.logStarted(is.Ref, rec.Run, pl, added, used, impl, req.ResumeFrom)
	stopProgress := a.followProgress(ctx, is.Ref, rec, filepath.Join(a.runDir(rec.Run), "stream.jsonl"))
	res, err := claudecode.Run(ctx, req)
	stopProgress()
	a.addCost(res)
	if err == nil && req.ResumeFrom != "" && claudecode.SessionNotFound(res) {
		// The session to fork from is gone: the run starts again in a fresh session of its own, as if it had not
		// tried to fork (ADR-005).
		a.logf("%s: run %s: session %s to fork from is gone; starting a fresh session", is.Ref, rec.Run, req.ResumeFrom)
		rec.Session = newUUID()
		o.Session, req.SessionID, req.ResumeFrom, in.Continued = rec.Session, rec.Session, "", false
		req.Prompt = prompt.Build(in)
		if err := a.writeLaunch(req.RunDir, launchOf(req, head)); err != nil {
			return o.fail(fmt.Sprintf(a.msg.prepare, err))
		}
		a.logStarted(is.Ref, rec.Run, pl, added, used, impl, "")
		stopProgress = a.followProgress(ctx, is.Ref, rec, filepath.Join(a.runDir(rec.Run), "stream.jsonl"))
		res, err = claudecode.Run(ctx, req)
		stopProgress()
		a.addCost(res)
	}
	if imagesOn {
		// The pictures are taken out before the worktree is put back, which would not remove them (they are
		// excluded), but would leave them for the next run.
		if _, cerr := sp.CollectPlanImages(filepath.Join(a.runDir(rec.Run), "plan-images")); cerr != nil {
			a.logf("%s: collect the images of plan run %s: %v", is.Ref, rec.Run, cerr)
		}
	}
	discarded := false
	if head != "" {
		// A plan run changes nothing; whatever it changed anyway is thrown away, also when it failed.
		var rerr error
		if discarded, rerr = sp.Restore(a.ctx, head); rerr != nil {
			return o.fail(fmt.Sprintf(a.msg.prepare, rerr))
		}
		// A project that lets its plan runs try changes out expects them thrown away: that is no news.
		discarded = discarded && !p.PlanPrototype
	}
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return nil
		}
		return o.fail(fmt.Sprintf(a.msg.start, err))
	case res.Canceled:
		return nil
	case res.TimedOut:
		return o.fail(fmt.Sprintf(a.msg.timeout, a.Config.Agent.Timeout))
	case res.Limit != nil:
		// The service refused the run on a limit: pause the host, and put the issue back in the queue to resume once
		// the pause ends (ADR-053). A fix run cannot wait in the queue, so it waits for a reply.
		until := a.pauseForLimit(res.Limit)
		a.logf("%s: run %s hit a usage limit (%s): %s", is.Ref, rec.Run, res.Limit.Kind, res.Limit.Message)
		a.Audit.Log("run.limited", map[string]any{"issue": is.Ref.String(), "run": rec.Run, "kind": res.Limit.Kind, "until": until.UTC().Format(time.RFC3339)})
		if pl.kind == fixRun {
			return o.limitedFix(a.Config.Host.Name, until)
		}
		return o.limited(a.Config.Host.Name, until)
	}
	if pl.kind == planRun {
		return a.planOutcome(ctx, res, pl, o, discarded, imagesOn)
	}
	d, problem := declaration(res)
	switch {
	case res.MaxTurns():
		return o.fail(fmt.Sprintf(a.msg.maxTurns, a.Config.Agent.MaxTurns))
	case problem != "" && res.IsError:
		return o.fail(fmt.Sprintf(a.msg.failed, problem))
	case problem != "":
		return o.fail(fmt.Sprintf(a.msg.noDeclaration, problem))
	case d.Status == "waiting":
		return o.wait(d, res.Denials)
	}
	o = a.finish(ctx, pl, sp, d, o)
	if o != nil && o.State == "done" {
		a.collectShots(is.Ref, sp, o)
	}
	return o
}

// collectShots moves the images a done run left for the issue to its run directory, where the write-back reads them
// (ADR-051), and says on the done post that they follow. A failure is recorded; it never undoes the done.
func (a *Agent) collectShots(ref forge.IssueRef, sp *workspace.Space, o *outcome) {
	names, skipped, err := sp.CollectScreenshots(filepath.Join(a.runDir(o.Run), "screenshots"))
	if err != nil {
		a.logf("%s: collect the screenshots of run %s: %v", ref, o.Run, err)
		a.Audit.Log("attachment.failed", map[string]any{"issue": ref.String(), "run": o.Run, "error": err.Error()})
		o.ShotsError = err.Error()
	}
	o.Shots, o.Skipped = names, skipped
	if len(names) > 0 || len(skipped) > 0 || o.ShotsError != "" {
		o.Body += "\n\n" + a.msg.shotsNext
	}
}

// finish handles a run that declared done: verify, check the output, push, open the pull request.
func (a *Agent) finish(ctx context.Context, pl *plan, sp *workspace.Space, d *Declaration, o *outcome) *outcome {
	p, is := pl.project, pl.issue
	if pl.fix != nil {
		// The done post names what the fix run fixed; the causes are written as the marker's values (fix=).
		o.Fix = pl.fix.cause
	}
	verified := a.msg.notVerified
	if cmd := p.VerifyCommand; cmd != "" {
		// The command runs in the worktree. It ran on the commit only when the worktree held the commit and nothing
		// else as it started: a file the run left uncommitted may be what made it pass.
		clean, cerr := sp.Clean(ctx)
		if cerr != nil {
			if ctx.Err() != nil {
				return nil
			}
			a.logf("%s: read the worktree before the verify command: %v; the done will not say verify=passed", is.Ref, cerr)
		}
		// The command runs code claude wrote, so it gets claude's environment: no forge token.
		out, err := a.shell(ctx, sp.Dir(), claudecode.WithGoCache(claudecode.Env(a.Env, "subscription"), goCacheDir(a.Env)), cmd)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return o.verify(fmt.Sprintf(a.msg.verifyFailed, cmd) + "\n\n```\n" + tail(out) + "\n```")
		}
		verified = fmt.Sprintf(a.msg.verified, cmd)
		o.Verified = cerr == nil && clean // the done says so (verify=passed), for the merge gate (ADR-089)
	}
	body := fmt.Sprintf("Closes #%d\n\n## %s\n\n%s\n\n## %s\n\n%s\n", is.Ref.Number, a.msg.prSummary, d.Summary, a.msg.prVerification, verified)
	problems, err := sp.CheckOutput(ctx, p.ProtectedPathsExtra, []string{d.Summary, body})
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return o.fail(fmt.Sprintf(a.msg.pushFailed, err))
	}
	if len(problems) > 0 {
		return o.verify(a.msg.notPushed + "\n\n- " + strings.Join(problems, "\n- "))
	}
	if err := a.push(ctx, sp); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		var pe *workspace.PushError
		if !errors.As(err, &pe) {
			return o.fail(fmt.Sprintf(a.msg.pushFailed, err))
		}
		out := workspace.Redact(pe.Output)
		if pe.Kind == workspace.PushTransient {
			return o.fail(fmt.Sprintf(a.msg.pushFailed, "\n\n```\n"+tail(out)+"\n```"))
		}
		made, limit := pl.fixesDone(), a.Config.Agent.FixAttempts()
		if pe.Kind == workspace.PushNonFastForward && made < limit {
			if err := sp.FetchIssueBranch(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return o.fail(fmt.Sprintf(a.msg.pushFailed, workspace.Redact(err.Error())))
			}
			return o.again(&fixInfo{cause: prompt.FixPush, report: out})
		}
		return o.pushRefused(pe.Kind, out, made, limit)
	}
	sha, err := sp.Head(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return o.fail(fmt.Sprintf(a.msg.pushFailed, err))
	}
	// A rerun pushes to the pull request an earlier run opened, such as a run resumed after done (ADR-042); opening
	// a second one would fail.
	gitlab := is.Ref.Kind() == forge.GitLab
	f := a.forgeOf(is.Ref)
	url, err := f.OpenChangeRequest(ctx, is.Ref.Owner, is.Ref.Repo, sp.IssueBranch(), p.BaseBranch)
	switch {
	case err == nil:
		line := a.msg.prUpdated
		if gitlab {
			line = a.msg.mrUpdated
		}
		return o.done(d, url, sha, fmt.Sprintf(line, url))
	case errors.Is(err, forge.ErrNotFound):
		url, err = f.CreateChangeRequest(ctx, forge.ChangeRequest{
			Owner: is.Ref.Owner, Repo: is.Ref.Repo, Title: is.Title, Body: body,
			Head: sp.IssueBranch(), Base: p.BaseBranch, Draft: true,
		})
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		if gitlab {
			return o.fail(fmt.Sprintf(a.msg.mrFailed, err))
		}
		return o.fail(fmt.Sprintf(a.msg.prFailed, err))
	}
	if gitlab {
		return o.done(d, url, sha, fmt.Sprintf(a.msg.mr, url))
	}
	return o.done(d, url, sha, fmt.Sprintf(a.msg.pr, url))
}

// shellWaitDelay is how long shell waits for the output pipe to close after it killed the command's process group.
const shellWaitDelay = 5 * time.Second

// shell runs cmd with sh in dir and env, within the run timeout, and returns its combined output. The command runs in
// a process group of its own: on the timeout or a cancel the whole group is killed, and a grandchild that still holds
// the output open cannot keep shell from returning (WaitDelay).
func (a *Agent) shell(ctx context.Context, dir string, env []string, cmd string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, a.Config.Agent.Timeout)
	defer cancel()
	c := exec.CommandContext(ctx, "sh", append([]string{"-c", cmd, "sh"}, args...)...)
	c.Dir = dir
	c.Env = env
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = shellWaitDelay
	out, err := c.CombinedOutput()
	return string(out), err
}

// tail is the end of a command's output: at most 40 lines and 4000 bytes.
func tail(s string) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	s = strings.Join(lines, "\n")
	if len(s) > 4000 {
		s = s[len(s)-4000:]
	}
	return strings.ReplaceAll(s, "```", "'''")
}

// planOutcome writes back the end of a plan run: its questions or its plan, never a push. A plan run that skips the
// questions and the approval hands the issue to the run that implements its plan instead.
func (a *Agent) planOutcome(ctx context.Context, res *claudecode.Result, pl *plan, o *outcome, discarded, imagesOn bool) *outcome {
	d, problem := planDeclaration(res, pl.skippable, pl.aligned)
	word := a.Config.Plan.ApproveWord
	switch {
	case res.MaxTurns():
		return o.fail(fmt.Sprintf(a.msg.maxTurns, a.Config.Agent.MaxTurns))
	case problem != "" && res.IsError:
		return o.fail(fmt.Sprintf(a.msg.failed, problem))
	case problem != "":
		return o.fail(fmt.Sprintf(a.msg.noDeclaration, problem))
	case d.Status == "questions", d.Status == planAlign:
		a.dropDiagrams(pl.issue.Ref, o.Run, d, pl.qNext)
		var up forge.Uploader
		if imagesOn {
			up, _ = a.forgeOf(pl.issue.Ref).(forge.Uploader)
		}
		a.attachPlanImages(ctx, pl.issue.Ref, o.Run, d, pl.qNext, filepath.Join(a.runDir(o.Run), "plan-images"), up)
		return o.planQuestions(d, pl.qNext, res.Fetched, res.Denials, discarded, word)
	case d.Status == planImplement:
		return o.planSkip(d, res.Fetched, res.Denials, discarded, pl.aligned)
	}
	return o.planText(d, res.Fetched, res.Denials, discarded, word)
}

// loadInstructions returns the user's additional instructions of kind for a run of p, read again for every run. A
// configuration that was not loaded from a file has none.
// grants returns the allow rules granted from the web inbox to the runs of ref that write files: every project's,
// the project's and the issue's, as the files hold them now (add-permission-grants). A rule the web inbox would
// refuse, written by hand, is left out and logged once; a file that cannot be read is logged and left out.
func (a *Agent) grants(p config.Project, ref forge.IssueRef) [][]string {
	if a.Config.Path == "" {
		return nil
	}
	s := permissions.For(a.Config.Path, nil)
	var out [][]string
	for _, sc := range []permissions.Scope{{}, {Project: p.Ref}, {Project: p.Ref, Issue: ref.Number}} {
		rules, err := s.Read(sc)
		if err != nil {
			a.logf("%s: read the allow rules of %s: %v; they are left out", ref, sc, err)
			continue
		}
		var ok []string
		for _, r := range rules {
			if why := permissions.Check(r); why != "" {
				a.mu.Lock()
				logged := a.badGrants[r]
				a.badGrants[r] = true
				a.mu.Unlock()
				if !logged {
					a.logf("the allow rule %q of %s %s; it is left out", r, sc, why)
				}
				continue
			}
			ok = append(ok, r)
		}
		out = append(out, ok)
	}
	return out
}

func (a *Agent) loadInstructions(kind instructions.Kind, p config.Project) instructions.Loaded {
	if a.Config.Path == "" {
		return instructions.Loaded{}
	}
	return instructions.For(a.Config.Path, nil).Load(kind, p.Ref)
}

// logStarted records, as claude starts, the allow rules the run added and the hashes of the instruction files it got,
// so that the audit log tells which permissions and which saved version of the instructions a run used: used are the
// plan or run instructions, impl the implement instructions. The text of the instructions is never logged, as for
// instructions.saved.
func (a *Agent) logStarted(ref forge.IssueRef, run string, pl *plan, added []string, used, impl instructions.Loaded, resumedFrom string) {
	fields := map[string]any{
		"issue": ref.String(), "run": run, "kind": pl.kind.String(), "allow": added, "resumed_from": resumedFrom,
		"instructions": map[string]string{"global": used.Global, "project": used.Project},
		"implement":    map[string]string{"global": impl.Global, "project": impl.Project},
	}
	if pl.kind == fixRun {
		fields["cause"] = pl.fix.cause
	}
	a.Audit.Log("run.started", fields)
}
