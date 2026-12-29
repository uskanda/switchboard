package fake

import (
	"context"
	"fmt"

	"github.com/uskanda/switchboard/internal/forge"
)

var _ forge.Merges = (*Forge)(nil)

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
