package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// pushBase commits body as name on origin's main, from a clone of its own.
func pushBase(t *testing.T, origin, name, body string) {
	t.Helper()
	seed := filepath.Join(t.TempDir(), "seed")
	git(t, filepath.Dir(seed), "clone", "-q", origin, seed)
	commit(t, seed, name, body)
	git(t, seed, "push", "-q", origin, "main")
}

func TestBaseFileReadsTheBaseBranchAndNeverTheWorktree(t *testing.T) {
	s, origin := space(t)
	pushBase(t, origin, ".claude/merge-rules.json", `{"notes":["base"]}`)
	dir, err := s.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The issue branch changes the file, commits another and leaves a third uncommitted: none of it shows.
	commit(t, dir, ".claude/merge-rules.json", `{"notes":["branch"]}`)
	commit(t, dir, "only-here.txt", "x")
	if err := os.WriteFile(filepath.Join(dir, "loose.txt"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.BaseFile(ctx, ".claude/merge-rules.json")
	if err != nil || !ok || string(got) != `{"notes":["base"]}` {
		t.Fatalf("BaseFile = %q, %v, %v; want the base branch's file", got, ok, err)
	}
	for _, name := range []string{"only-here.txt", "loose.txt", "missing/none.json"} {
		if got, ok, err := s.BaseFile(ctx, name); err != nil || ok || got != nil {
			t.Errorf("BaseFile(%s) = %q, %v, %v; want no file", name, got, ok, err)
		}
	}
}

func TestBaseFileOfADirectoryIsNoFile(t *testing.T) {
	s, origin := space(t)
	pushBase(t, origin, "docs/a.md", "a")
	if _, err := s.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.BaseFile(ctx, "docs"); err != nil || ok {
		t.Fatalf("BaseFile(docs) = %q, %v, %v; want no file", got, ok, err)
	}
}

// The review of an issue reads its done commit in a worktree of its own: what the issue's worktree holds besides the
// commit is not there, and the issue's worktree is left as it is.
func TestTheReviewWorktreeHoldsTheCommitAlone(t *testing.T) {
	s, dir, _ := prepared(t)
	commit(t, dir, "a.txt", "a")
	sha := git(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "loose.txt"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := *s
	r.Review = true
	rdir, err := r.PrepareReview(ctx, sha)
	if err != nil {
		t.Fatal(err)
	}
	if rdir == dir || rdir != r.Dir() {
		t.Fatalf("the review worktree is %s; the issue's is %s", rdir, dir)
	}
	if got := git(t, rdir, "rev-parse", "HEAD"); got != sha {
		t.Fatalf("the review worktree is on %s, want %s", got, sha)
	}
	if _, err := os.Stat(filepath.Join(rdir, "a.txt")); err != nil {
		t.Errorf("the committed file is missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rdir, "loose.txt")); !os.IsNotExist(err) {
		t.Errorf("the file left uncommitted in the issue's worktree is in the review's: %v", err)
	}
	changed, err := r.EndReview(ctx, sha)
	if err != nil || changed {
		t.Fatalf("EndReview of an untouched worktree = %v, %v; want false", changed, err)
	}
	if _, err := os.Stat(rdir); !os.IsNotExist(err) {
		t.Errorf("the review worktree is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "loose.txt")); err != nil {
		t.Errorf("the issue's worktree lost its uncommitted file: %v", err)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != sha {
		t.Errorf("the issue's worktree moved to %s", got)
	}
}

// Whatever a review run wrote in its worktree is reported, and goes away with the worktree. A worktree a stopped
// review left is replaced by the next one.
func TestEndReviewTellsWhatTheRunChanged(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, rdir string){
		"an untracked file": func(t *testing.T, rdir string) {
			if err := os.WriteFile(filepath.Join(rdir, "stray.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a changed file": func(t *testing.T, rdir string) {
			if err := os.WriteFile(filepath.Join(rdir, "a.txt"), []byte("b"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a commit": func(t *testing.T, rdir string) { commit(t, rdir, "b.txt", "b") },
	} {
		t.Run(name, func(t *testing.T) {
			s, dir, _ := prepared(t)
			commit(t, dir, "a.txt", "a")
			sha := git(t, dir, "rev-parse", "HEAD")
			r := *s
			r.Review = true
			rdir, err := r.PrepareReview(ctx, sha)
			if err != nil {
				t.Fatal(err)
			}
			change(t, rdir)
			// A review that was stopped leaves its worktree: the next one starts from the commit again.
			if rdir, err = r.PrepareReview(ctx, sha); err != nil {
				t.Fatal(err)
			}
			if got := git(t, rdir, "status", "--porcelain", "--untracked-files=all"); got != "" || git(t, rdir, "rev-parse", "HEAD") != sha {
				t.Fatalf("the worktree a stopped review left was kept: %q", got)
			}
			change(t, rdir)
			changed, err := r.EndReview(ctx, sha)
			if err != nil || !changed {
				t.Fatalf("EndReview = %v, %v; want true", changed, err)
			}
			if _, err := os.Stat(rdir); !os.IsNotExist(err) {
				t.Errorf("the review worktree is still there: %v", err)
			}
			if got := git(t, dir, "rev-parse", "HEAD"); got != sha {
				t.Errorf("the issue's branch moved to %s", got)
			}
		})
	}
}

func TestRemoveReviewWithoutAWorktreeDoesNothing(t *testing.T) {
	s, _, _ := prepared(t)
	r := *s
	r.Review = true
	if err := r.RemoveReview(ctx); err != nil {
		t.Fatal(err)
	}
}
