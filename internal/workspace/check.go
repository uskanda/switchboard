package workspace

import (
	"context"
	"os"
	"path/filepath"
)

// PrepareCheck fetches the base branch and returns the worktree of a scheduled check at its tip, detached: no branch
// is made. In a worktree an earlier run left, changes to tracked files and untracked files are thrown away; ignored
// files, such as dependencies, stay. A worktree git cannot put back is made anew.
func (s *Space) PrepareCheck(ctx context.Context) (string, error) {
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
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if err = s.resetCheck(ctx, dir); err == nil || ctx.Err() != nil {
			return dir, err
		}
	}
	// Either there is none, or a stopped run left it broken (a stale index.lock, say). Nothing in it is worth keeping.
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return "", err
	}
	// --force: git may still list a worktree whose directory is gone.
	_, err = s.git(ctx, s.Repo, nil, "worktree", "add", "-q", "--force", "--detach", dir, s.base())
	return dir, err
}

func (s *Space) resetCheck(ctx context.Context, dir string) error {
	if _, err := s.git(ctx, dir, nil, "checkout", "-q", "--force", "--detach", s.base()); err != nil {
		return err
	}
	_, err := s.git(ctx, dir, nil, "clean", "-ffdq")
	return err
}
