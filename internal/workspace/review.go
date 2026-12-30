package workspace

import (
	"context"
	"os"
)

// The worktree of a review run (ADR-090): the done commit of an issue, checked out detached, apart from the issue's
// own worktree. What the run that made the change left uncommitted is not in it, and whatever the review run writes
// there goes away with it. It lives only while the review runs.

// PrepareReview fetches the base branch and returns a new worktree of the review, detached at commit sha. A worktree
// a stopped review left is thrown away first. Review must be set.
func (s *Space) PrepareReview(ctx context.Context, sha string) (string, error) {
	env, cleanup, err := s.authEnv()
	if err != nil {
		return "", err
	}
	defer cleanup()
	defer s.lockClone()()
	if _, err := s.git(ctx, s.Repo, env, "fetch", "-q", "origin", s.Base); err != nil {
		return "", err
	}
	dir := s.Dir()
	if err := s.dropReview(ctx, dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return "", err
	}
	// --force: git may still list a worktree whose directory is gone.
	_, err = s.git(ctx, s.Repo, nil, "worktree", "add", "-q", "--force", "--detach", dir, sha)
	return dir, err
}

// EndReview removes the worktree of the review, and reports whether the run left it changed: off commit sha, or with
// changes or untracked files. A worktree that cannot be read counts as changed.
func (s *Space) EndReview(ctx context.Context, sha string) (bool, error) {
	dir := s.Dir()
	head, herr := s.git(ctx, dir, nil, "rev-parse", "HEAD")
	status, serr := s.git(ctx, dir, nil, "status", "--porcelain", "--untracked-files=all")
	defer s.lockClone()()
	if err := s.dropReview(ctx, dir); err != nil {
		return true, err
	}
	if herr != nil {
		return true, herr
	}
	if serr != nil {
		return true, serr
	}
	return head != sha || status != "", nil
}

// RemoveReview removes the worktree of the review, if a stopped review run left one.
func (s *Space) RemoveReview(ctx context.Context) error {
	defer s.lockClone()()
	return s.dropReview(ctx, s.Dir())
}

// dropReview removes the review worktree dir and git's record of it. Call it with the clone locked.
func (s *Space) dropReview(ctx context.Context, dir string) error {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil
	}
	if _, err := s.git(ctx, s.Repo, nil, "worktree", "remove", "--force", dir); err == nil {
		return nil
	}
	// A stopped run can leave a worktree git cannot remove (a stale index.lock, say). Nothing in it is worth keeping;
	// the record git keeps of it is replaced when the worktree is made again.
	return os.RemoveAll(dir)
}
