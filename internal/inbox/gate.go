package inbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/gate"
	"github.com/uskanda/switchboard/internal/labels"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/mergerules"
)

// ErrNotDone reports an issue the merge gate does not judge: it is closed, or no longer done.
var ErrNotDone = errors.New("not an open done issue")

// GateSource is what the merge gate reads the forge with, apart from the issue's thread: the inbox token's clients
// for the CI and for the changes. Reads, when set, keeps what need not be read again; nil reads everything each time.
type GateSource struct {
	CI      forge.CI
	Changes forge.Changes
	Reads   *GateReads
}

// GateJudgment is what the gate decided on one done issue: the level it judged at, whether it merges, the reason
// when it does not, and the change request and commit of the done post ("" and 0 when the post names none).
type GateJudgment struct {
	Level  config.Merge
	Merge  bool
	Reason string
	CR     int
	SHA    string
	// Unread says that the verdict rests on a read the forge did not answer, or answered with nothing: the next
	// look may find otherwise, with no change of the issue.
	Unread bool
	// Basis is what a merge verdict rests on, and Review the answer of the review it took; both are empty on a
	// hold. They go into the record the gate leaves on a change request it merged.
	Basis  gate.Basis
	Review GateReview
	// Merged is set by GateMerge when the forge merged the change request. Detail is what the forge said when it
	// refused (Reason is then gate.Refused): one short line, shown to a person as the forge's words.
	Merged bool
	Detail string
	// Base is the project's base branch, which a change request the gate merges targets.
	Base string
}

// GateReview is the answer of a review note the gate took: its values, and none of its text.
type GateReview struct {
	Blocking int
	Floor    string
	Critical string
	Single   string
}

// GateObserve reports whether the project of ref only records what the gate decides (merge_observe); true for an
// issue of no project.
func (b *Inbox) GateObserve(ref forge.IssueRef) bool {
	p, ok := b.project(ref.Kind(), ref.Owner, ref.Repo)
	return !ok || p.MergeObserve
}

// GateCovers reports whether the merge gate covers a project: one whose merge is always or auto.
func (b *Inbox) GateCovers() bool {
	for _, p := range b.Config.Projects {
		if l := p.MergeLevel(); l == config.MergeAlways || l == config.MergeAuto {
			return true
		}
	}
	return false
}

// GateLevel is the merge of the project of ref, as configured; config.MergeNever for an issue of no project.
func (b *Inbox) GateLevel(ref forge.IssueRef) config.Merge {
	p, ok := b.project(ref.Kind(), ref.Owner, ref.Repo)
	if !ok {
		return config.MergeNever
	}
	return p.MergeLevel()
}

// GateJudge judges the done issue ref for the merge gate (ADR-089) at level, the project's merge in effect. It reads
// the thread, and of the forge only what gate.Judge asks for, in its order: a condition the thread does not meet
// costs no other read. What could not be read holds the change (gate.Unreadable, or gate.RulesInvalid for the
// rules); only a rate limit and an ended ctx are errors, as is ErrNotDone for an issue that is not open and done.
//
// stamp names the issue as the listing showed it (its update time and count of comments): while it stays the same,
// the thread read for it is used again. An empty stamp always reads the thread.
func (b *Inbox) GateJudge(ctx context.Context, src GateSource, ref forge.IssueRef, level config.Merge, stamp string) (*GateJudgment, error) {
	if src.CI == nil || src.Changes == nil {
		return nil, fmt.Errorf("no client reads change requests on %s", forgeName(ref.Kind()))
	}
	p, ok := b.project(ref.Kind(), ref.Owner, ref.Repo)
	if !ok {
		return nil, wrap(ErrNotFound, fmt.Errorf("%s is not of a configured project", refString(ref)))
	}
	in, err := b.gateThread(ctx, src.Reads, ref, stamp)
	if err != nil {
		return nil, err
	}
	in.Level, in.BaseBranch, in.ProtectedExtra = level, p.BaseBranch, p.ProtectedPathsExtra
	out := &GateJudgment{Level: level, Base: p.BaseBranch}
	if in.Done != nil {
		out.CR, out.SHA = in.Done.CR, in.Done.SHA
	}
	r := &gateReader{src: src, ref: ref, base: p.BaseBranch}
	// Each turn makes the one read the judgment asks for, so the loop ends after the five reads there are.
	for range 8 {
		v := gate.Judge(in)
		var err error
		switch v.Need {
		case gate.NeedNothing:
			out.Merge, out.Reason, out.Unread = v.Merge, v.Reason, r.unread
			if v.Merge && v.Basis != nil {
				out.Basis = *v.Basis
				if n, ok := in.Review.ReviewAnswer(); ok {
					out.Review = GateReview{Blocking: n, Floor: in.Review.Floor, Critical: in.Review.Critical, Single: in.Review.Single}
				}
			}
			return out, nil
		case gate.NeedChange:
			in.Change, err = r.change(ctx, in.Done.CR)
		case gate.NeedFiles:
			in.Files, err = r.files(ctx, in.Done.CR, in.Change.State.Head)
		case gate.NeedChecks:
			in.Checks, err = r.checks(ctx, in.Done.SHA)
		case gate.NeedBaseChecks:
			in.BaseChecks, err = r.baseChecks(ctx)
		case gate.NeedRules:
			in.Rules, err = r.rules(ctx)
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("the gate's judgment of %s asks for more reads than there are", refString(ref))
}

// detailMax is how many characters of a forge's refusal the gate keeps.
const detailMax = 200

// oneLine is s on one line of at most detailMax characters, without control characters: what a forge said, kept
// short enough to show beside a reason.
func oneLine(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > detailMax {
		s = string(r[:detailMax-1]) + "…"
	}
	return s
}

// GateMerge judges the done issue ref afresh at level, and merges its change request with m, the inbox token's
// client, when every condition of the gate holds (ADR-089). Nothing kept of earlier reads is used: the thread and
// every read of the forge are made again, so what src.Reads holds is neither read nor replaced. The merge is the one
// a person presses: at the commit of the done post, with a draft marked ready first, and with the issue left alone.
//
// It returns the judgment, with Merged set when the forge merged. A forge that refuses makes it a hold: gate.Pushed
// when the head moved in between, gate.Refused with what the forge said in Detail, and gate.Forbidden for a token
// that may not merge. Anything else that went wrong is an error. When it was the merge itself that failed, the
// judgment to merge comes back with the error: the forge may have merged all the same, and the caller can ask it.
func (b *Inbox) GateMerge(ctx context.Context, src GateSource, m forge.Merges, ref forge.IssueRef, level config.Merge) (*GateJudgment, error) {
	if m == nil {
		return nil, fmt.Errorf("no client merges on %s", forgeName(ref.Kind()))
	}
	src.Reads = nil
	j, err := b.GateJudge(ctx, src, ref, level, "")
	if err != nil || !j.Merge {
		return j, err
	}
	err = m.MergeChangeRequest(ctx, ref.Owner, ref.Repo, j.CR, j.SHA)
	var nm *forge.NotMergeableError
	switch {
	case err == nil:
		j.Merged = true
		return j, nil
	case errors.Is(err, forge.ErrHeadMoved):
		j.Reason = gate.Pushed
	case errors.As(err, &nm):
		j.Reason, j.Detail = gate.Refused, oneLine(nm.Reason)
	case errors.Is(err, forge.ErrForbidden):
		j.Reason = gate.Forbidden
	default:
		return j, err
	}
	j.Merge, j.Basis, j.Review = false, gate.Basis{}, GateReview{}
	return j, nil
}

// gateThread is the part of the gate's input that comes from the issue's thread.
func (b *Inbox) gateThread(ctx context.Context, reads *GateReads, ref forge.IssueRef, stamp string) (gate.Input, error) {
	if in, ok := reads.thread(ref, stamp); ok {
		return in, nil
	}
	agentID, err := b.agentID(ctx, ref)
	if err != nil {
		return gate.Input{}, err
	}
	trusted, err := b.trustedIDs(ctx, ref.Kind())
	if err != nil {
		return gate.Input{}, err
	}
	// Thread, not Comments: it tells who last edited each comment.
	is, comments, err := b.forgeOf(ref.Kind()).Thread(ctx, ref)
	if err != nil {
		return gate.Input{}, err
	}
	n := b.Config.Labels
	if is.State != "open" || labels.StateOf(is.Labels, n) != n.Done {
		reads.forget(ref)
		return gate.Input{}, wrap(ErrNotDone, fmt.Errorf("%s is not open and done", refString(ref)))
	}
	// An edit by the agent's account or a trusted person leaves a post what it was; any other, or one the forge names
	// no editor of, makes its marker someone else's word.
	own := func(c *forge.Comment) bool {
		e := c.Edit
		return !e.Edited || (!e.Unknown && e.Editor != nil && (e.Editor.ID == agentID || trusted[e.Editor.ID]))
	}
	var in gate.Input
	dc, dm := latestOf(comments, agentID, marker.Done)
	if dc != nil {
		in.Done = dm
		in.Edited = !own(dc)
		in.Instructed = instructedAfter(comments, dc.ID, agentID, trusted)
		// The agent's latest review note after the done post.
		for i := len(comments) - 1; i >= 0 && comments[i].ID != dc.ID; i-- {
			c := &comments[i]
			if c.Author.ID != agentID {
				continue
			}
			if m, ok := marker.Parse(c.Body); ok && m.IsReview() {
				in.Review = m
				in.Edited = in.Edited || !own(c)
				break
			}
		}
	}
	if _, check := marker.CheckOf(is.Body); check && is.Author.ID == agentID {
		in.CheckIssue = true
		for i := range comments {
			c := &comments[i]
			if !trusted[c.Author.ID] || !own(c) {
				continue
			}
			// A comment that carries a marker is the agent's, or a check's report, whoever the account belongs to.
			if _, marked := marker.Parse(c.Body); marked {
				continue
			}
			if _, marked := marker.CheckOf(c.Body); marked {
				continue
			}
			in.Attended = true
			break
		}
	}
	reads.keepThread(ref, stamp, in)
	return in, nil
}

// gateReader makes the reads of the forge gate.Judge asks for. A read the forge refused or cut short comes back as
// not OK, which holds the change; a rate limit or an ended ctx comes back as an error, which is no verdict.
type gateReader struct {
	src    GateSource
	ref    forge.IssueRef
	base   string
	unread bool // a read came back as not OK
}

// fatal reports whether err ends the judgment without a verdict.
func fatal(ctx context.Context, err error) bool {
	var rl *forge.RateLimitError
	return ctx.Err() != nil || errors.As(err, &rl)
}

func (r *gateReader) change(ctx context.Context, number int) (*gate.Change, error) {
	st, err := r.src.CI.ChangeRequestHead(ctx, r.ref.Owner, r.ref.Repo, number)
	switch {
	case err == nil && st != nil:
		return &gate.Change{OK: true, State: *st}, nil
	case fatal(ctx, err):
		return nil, err
	}
	r.unread = true
	return &gate.Change{}, nil
}

func (r *gateReader) files(ctx context.Context, number int, head string) (*gate.Files, error) {
	if set, ok := r.src.Reads.filesOf(r.ref, number, head); ok {
		return &gate.Files{OK: true, Set: set}, nil
	}
	set, err := r.src.Changes.ChangeRequestFiles(ctx, r.ref.Owner, r.ref.Repo, number)
	switch {
	case err == nil && set != nil && len(set.Files) > 0:
		r.src.Reads.keepFiles(r.ref, number, *set)
		return &gate.Files{OK: true, Set: *set}, nil
	case err == nil && set != nil:
		// No file: the forge may still prepare the change request. The list is not kept, and gate.Judge holds on it.
		r.unread = true
		return &gate.Files{OK: true, Set: *set}, nil
	case fatal(ctx, err):
		return nil, err
	}
	r.unread = true
	return &gate.Files{}, nil
}

func (r *gateReader) checks(ctx context.Context, sha string) (*gate.Checks, error) {
	checks, err := r.src.CI.CommitChecks(ctx, r.ref.Owner, r.ref.Repo, sha)
	switch {
	case err == nil:
		return &gate.Checks{OK: true, List: checks}, nil
	case fatal(ctx, err):
		return nil, err
	}
	r.unread = true
	return &gate.Checks{}, nil
}

// baseOf reads the head of the project's base branch and its checks, once a round.
func (r *gateReader) baseOf(ctx context.Context) (gateBase, error) {
	key := r.ref.Kind() + ":" + r.ref.Project() + ":" + r.base
	if b, ok := r.src.Reads.baseOf(key); ok {
		return b, nil
	}
	var b gateBase
	sha, err := r.src.CI.BranchHead(ctx, r.ref.Owner, r.ref.Repo, r.base)
	if err == nil {
		b.sha = sha
		b.checks, err = r.src.CI.CommitChecks(ctx, r.ref.Owner, r.ref.Repo, sha)
	}
	switch {
	case err == nil:
		b.ok = true
		r.src.Reads.keepBase(key, b)
	case fatal(ctx, err):
		return gateBase{}, err
	default:
		r.unread = true
	}
	return b, nil
}

func (r *gateReader) baseChecks(ctx context.Context) (*gate.Checks, error) {
	b, err := r.baseOf(ctx)
	if err != nil {
		return nil, err
	}
	return &gate.Checks{OK: b.ok, List: b.checks}, nil
}

// rules reads the project's rules from its base branch, once for each commit the base is at. A change request never
// sets the rules it is judged by: its own copy of the file is not read.
func (r *gateReader) rules(ctx context.Context) (*gate.Rules, error) {
	b, err := r.baseOf(ctx)
	if err != nil {
		return nil, err
	}
	if !b.ok {
		return &gate.Rules{State: gate.RulesBad}, nil
	}
	key := r.ref.Kind() + ":" + r.ref.Project() + ":" + r.base
	if ru, ok := r.src.Reads.rulesOf(key, b.sha); ok {
		return &ru, nil
	}
	data, found, err := r.src.Changes.BranchFile(ctx, r.ref.Owner, r.ref.Repo, r.base, mergerules.Path)
	var out gate.Rules
	switch {
	case err != nil && fatal(ctx, err):
		return nil, err
	case err != nil:
		r.unread = true
		return &gate.Rules{State: gate.RulesBad}, nil // not kept: read again at the next look
	case !found:
		out.State = gate.RulesNone
	default:
		parsed, perr := mergerules.Parse(data)
		if perr != nil {
			out.State = gate.RulesBad
		} else {
			out.State, out.Rules = gate.RulesRead, parsed
		}
	}
	r.src.Reads.keepRules(key, b.sha, out)
	return &out, nil
}

// gateBase is the head of a base branch and its checks, as read in one round.
type gateBase struct {
	ok     bool
	sha    string
	checks []forge.Check
}

// GateReads keeps what the merge gate read, so that it reads again only what may have changed: the thread of an
// issue while the listing shows it unchanged, the files of a change request while its head stays, the rules of a
// project while its base branch stays at one commit, and the head of a base branch with its checks within one
// round, for every issue of the project. Only what was read whole is kept. It is safe for concurrent use, and a nil
// *GateReads keeps nothing.
type GateReads struct {
	mu      sync.Mutex
	threads map[string]keptThread
	files   map[string]keptFiles
	rules   map[string]keptRules
	bases   map[string]gateBase
}

type keptThread struct {
	stamp string
	in    gate.Input
}

type keptFiles struct {
	number int
	set    forge.ChangeSet
}

type keptRules struct {
	sha   string
	rules gate.Rules
}

// NewGateReads returns an empty GateReads.
func NewGateReads() *GateReads {
	return &GateReads{threads: map[string]keptThread{}, files: map[string]keptFiles{}, rules: map[string]keptRules{}, bases: map[string]gateBase{}}
}

// NewRound starts a round of judgments: the base branches are read again.
func (r *GateReads) NewRound() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bases = map[string]gateBase{}
}

// Keep drops what is kept of the issues that are not in refs, the issues a listing shows as done.
func (r *GateReads) Keep(refs map[string]bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.threads {
		if !refs[k] {
			delete(r.threads, k)
		}
	}
	for k := range r.files {
		if !refs[k] {
			delete(r.files, k)
		}
	}
}

func (r *GateReads) forget(ref forge.IssueRef) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.threads, refString(ref))
	delete(r.files, refString(ref))
}

func (r *GateReads) thread(ref forge.IssueRef, stamp string) (gate.Input, bool) {
	if r == nil || stamp == "" {
		return gate.Input{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.threads[refString(ref)]
	if !ok || k.stamp != stamp {
		return gate.Input{}, false
	}
	return k.in, true
}

func (r *GateReads) keepThread(ref forge.IssueRef, stamp string, in gate.Input) {
	if r == nil || stamp == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.threads[refString(ref)] = keptThread{stamp: stamp, in: in}
}

func (r *GateReads) filesOf(ref forge.IssueRef, number int, head string) (forge.ChangeSet, bool) {
	if r == nil {
		return forge.ChangeSet{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.files[refString(ref)]
	if !ok || k.number != number || k.set.Head != head {
		return forge.ChangeSet{}, false
	}
	return k.set, true
}

func (r *GateReads) keepFiles(ref forge.IssueRef, number int, set forge.ChangeSet) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[refString(ref)] = keptFiles{number: number, set: set}
}

func (r *GateReads) baseOf(key string) (gateBase, bool) {
	if r == nil {
		return gateBase{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.bases[key]
	return b, ok
}

func (r *GateReads) keepBase(key string, b gateBase) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bases[key] = b
}

func (r *GateReads) rulesOf(key, sha string) (gate.Rules, bool) {
	if r == nil {
		return gate.Rules{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.rules[key]
	if !ok || k.sha != sha {
		return gate.Rules{}, false
	}
	return k.rules, true
}

func (r *GateReads) keepRules(key, sha string, rules gate.Rules) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules[key] = keptRules{sha: sha, rules: rules}
}
