package forge

import (
	"context"
	"errors"
)

// ErrNotMerged reports a change request that is not merged: MergedCommit has no commit to name.
var ErrNotMerged = errors.New("not merged")

// MergeRecords is what the merge gate does on a forge after it merged a change request (ADR-089): it reads the
// commit the merge put on the base branch, and leaves its record as a comment on the change request. It is kept
// apart from Forge, as Merges is: only the inbox service calls it, with the inbox token.
type MergeRecords interface {
	// MergedCommit returns the commit the merged change request number put at the head of its base branch: the merge
	// commit, the squash commit, or the last of its own commits, by how the forge merged it. It is empty when the
	// forge names none, and an error that matches ErrNotMerged for a change request that is not merged.
	MergedCommit(ctx context.Context, owner, repo string, number int) (string, error)
	// NoteChangeRequest posts body as a comment on the change request number, whether it is open or merged.
	NoteChangeRequest(ctx context.Context, owner, repo string, number int, body string) error
}
