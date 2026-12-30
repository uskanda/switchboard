package fake

import (
	"context"
	"fmt"
	"time"

	"github.com/uskanda/switchboard/internal/forge"
)

var (
	_ forge.Merges       = (*Forge)(nil)
	_ forge.MergeRecords = (*Forge)(nil)
)

// Change is the state of one pull request (merge request) as the merge sees it.
type Change struct {
	Draft  bool
	Head   string
	Merged bool
	// Refuse, when set, is the reason the forge refuses to merge it.
	Refuse string
	// Conflict is whether it conflicts with its base, which the forge refuses to merge; Closed whether it was closed
	// without a merge; Computing whether the forge still computes the conflict, which ChangeRequestHead reports.
	Conflict  bool
	Closed    bool
	Computing bool
	// Base is the branch it targets, which ChangeRequestHead reports.
	Base string
	// Lands is the commit a merge of it puts at the head of Base, which MergedCommit then names and BranchHead
	// follows; without it a merge names no commit.
	Lands string
	// Notes are the comments NoteChangeRequest posted on it, in order.
	Notes []string
}

func changeKey(owner, repo string, number int) string {
	return fmt.Sprintf("%s/%s#%d", owner, repo, number)
}

// SetChange records the state of change request number of owner/repo.
func (f *Forge) SetChange(owner, repo string, number int, c Change) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.changes == nil {
		f.changes = map[string]*Change{}
	}
	f.changes[changeKey(owner, repo, number)] = &c
}

// ChangeState returns the state of change request number of owner/repo, and whether there is one.
func (f *Forge) ChangeState(owner, repo string, number int) (Change, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.changes[changeKey(owner, repo, number)]
	if !ok {
		return Change{}, false
	}
	return *c, true
}

// MergeChangeRequest implements forge.Merges. FailMerge, when set, is returned instead.
func (f *Forge) MergeChangeRequest(_ context.Context, owner, repo string, number int, sha string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailMerge != nil {
		return f.FailMerge
	}
	c, ok := f.changes[changeKey(owner, repo, number)]
	switch {
	case !ok:
		return forge.ErrNotFound
	case c.Merged:
		return &forge.NotMergeableError{Reason: fmt.Sprintf("#%d is already merged", number)}
	case c.Closed:
		return &forge.NotMergeableError{Reason: fmt.Sprintf("#%d is closed", number)}
	case c.Head != sha:
		return forge.ErrHeadMoved
	case c.Refuse != "":
		return &forge.NotMergeableError{Reason: c.Refuse}
	case c.Conflict:
		return &forge.NotMergeableError{Reason: "Pull Request is not mergeable"}
	}
	c.Draft, c.Merged = false, true
	f.mergeCalls++
	defer func() { f.FailAfterMerge = nil }()
	if c.Lands != "" && c.Base != "" {
		s := f.ciState()
		if s.branches == nil {
			s.branches = map[string]string{}
		}
		s.branches[owner+"/"+repo+":"+c.Base] = c.Lands
	}
	return f.FailAfterMerge
}

// Merges is how many change requests MergeChangeRequest merged.
func (f *Forge) Merges() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mergeCalls
}

// MergedCommit implements forge.MergeRecords. FailMergedCommit, when set, is returned instead.
func (f *Forge) MergedCommit(_ context.Context, owner, repo string, number int) (string, error) {
	f.mu.Lock()
	hook := f.OnMergedCommit
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailMergedCommit != nil {
		return "", f.FailMergedCommit
	}
	c, ok := f.changes[changeKey(owner, repo, number)]
	switch {
	case !ok:
		return "", forge.ErrNotFound
	case !c.Merged:
		return "", fmt.Errorf("fake: #%d: %w", number, forge.ErrNotMerged)
	}
	return c.Lands, nil
}

// NoteChangeRequest implements forge.MergeRecords. FailNote, when set, is returned instead.
func (f *Forge) NoteChangeRequest(_ context.Context, owner, repo string, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailNote != nil {
		return f.FailNote
	}
	c, ok := f.changes[changeKey(owner, repo, number)]
	if !ok {
		return forge.ErrNotFound
	}
	c.Notes = append(c.Notes, body)
	return nil
}

// changeHead is the state of a change request recorded with SetChange, for ChangeRequestHead; nil when there is none.
// Call it with f.mu held.
func (f *Forge) changeHead(owner, repo string, number int) *forge.ChangeRequestState {
	c, ok := f.changes[changeKey(owner, repo, number)]
	if !ok {
		return nil
	}
	st := &forge.ChangeRequestState{State: forge.CROpen, Head: c.Head, Base: c.Base, Conflict: c.Conflict, Computing: c.Computing}
	switch {
	case c.Merged:
		st.State = forge.CRMerged
	case c.Closed:
		st.State = forge.CRClosed
	}
	return st
}

// datedCommit is a commit of a branch with the date its committer gave it.
type datedCommit struct {
	forge.Commit
	at time.Time
}

// AddCommit puts c on branch of owner/repo, dated at by its committer.
func (f *Forge) AddCommit(owner, repo, branch string, c forge.Commit, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commits == nil {
		f.commits = map[string][]datedCommit{}
	}
	key := owner + "/" + repo + ":" + branch
	f.commits[key] = append(f.commits[key], datedCommit{c, at})
}

// CommitsSince implements forge.MergeRecords: the commits added with AddCommit that are dated at since or later, the
// last added first. FailCommits, when set, is returned instead.
func (f *Forge) CommitsSince(_ context.Context, owner, repo, branch string, since time.Time) ([]forge.Commit, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := owner + "/" + repo + ":" + branch
	f.commitReads++
	f.lastCommits, f.lastSince = key, since
	if f.FailCommits != nil {
		return nil, false, f.FailCommits
	}
	var out []forge.Commit
	all := f.commits[key]
	for i := len(all) - 1; i >= 0; i-- {
		if !all[i].at.Before(since) {
			out = append(out, all[i].Commit)
		}
	}
	return out, false, nil
}

// CommitReads is how many times CommitsSince was called.
func (f *Forge) CommitReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commitReads
}

// LastCommitRead is the branch of the last CommitsSince call, as "owner/repo:branch", and its since.
func (f *Forge) LastCommitRead() (string, time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastCommits, f.lastSince
}
