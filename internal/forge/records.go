package forge

import (
	"context"
	"errors"
	"time"
)

// ErrNotMerged reports a change request that is not merged: MergedCommit has no commit to name.
var ErrNotMerged = errors.New("not merged")

// Commit is a commit of a branch as the merge gate reads it: its hash, and its whole message.
type Commit struct {
	SHA     string
	Message string
}

// CommitPages is how many pages of 100 commits CommitsSince reads of one branch.
const CommitPages = 10

// MergeRecords is what the merge gate does on a forge after it merged a change request (ADR-089): it reads the
// commit the merge put on the base branch, leaves its record as a comment on the change request, and reads what
// was put on the base branch since. It is kept apart from Forge, as Merges is: only the inbox service calls it, with
// the inbox token.
type MergeRecords interface {
	// MergedCommit returns the commit the merged change request number put at the head of its base branch: the merge
	// commit, the squash commit, or the last of its own commits, by how the forge merged it. It is empty when the
	// forge names none, and an error that matches ErrNotMerged for a change request that is not merged.
	MergedCommit(ctx context.Context, owner, repo string, number int) (string, error)
	// NoteChangeRequest posts body as a comment on the change request number, whether it is open or merged.
	NoteChangeRequest(ctx context.Context, owner, repo string, number int, body string) error
	// CommitsSince lists the commits branch holds whose committer dated them at since or later, the newest first.
	// The commits a merge commit brought to the branch are among them. It reads at most CommitPages pages, and more
	// reports that the branch holds further commits it did not read.
	CommitsSince(ctx context.Context, owner, repo, branch string, since time.Time) (commits []Commit, more bool, err error)
}
