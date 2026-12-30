// Package workspace manages the git worktree of one issue: creating it, checking the Claude Code configuration
// before a run, checking the output before a push, and pushing the issue branch.
package workspace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// cloneLocks serializes the git commands that write a clone's own files (its config, its worktree list, its
// branches): runs of one project create and remove their worktrees from the same clone, and git refuses a second
// writer of .git/config. By the clone's path.
var cloneLocks sync.Map

// lockClone holds the clone of s until the returned function is called.
func (s *Space) lockClone() func() {
	m, _ := cloneLocks.LoadOrStore(filepath.Clean(s.Repo), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// Space is the worktree of one issue, of the review of one issue, or of one scheduled check.
type Space struct {
	Repo   string // the local clone of the project
	Root   string // the directory under which this project's worktrees live
	Base   string // the base branch
	Number int    // the issue number
	Branch string // the issue branch; switchboard/issue-<n> when empty
	// Check, when set, names the scheduled check the worktree is for; Number and Branch are then unused.
	Check string
	// Review says that the worktree is the one a review run reads the issue's done commit in (PrepareReview).
	Review bool
	Env    []string
	// Token, when set, is offered to git push through GIT_ASKPASS for https remotes. It never reaches claude.
	Token string
	// TokenUser is the user name offered with Token: x-access-token (GitHub) when empty, oauth2 for GitLab.
	TokenUser string
}

// Dir is the worktree path.
func (s *Space) Dir() string {
	if s.Check != "" {
		return filepath.Join(s.Root, "check-"+s.Check)
	}
	if s.Review {
		return filepath.Join(s.Root, fmt.Sprintf("review-%d", s.Number))
	}
	return filepath.Join(s.Root, fmt.Sprintf("issue-%d", s.Number))
}

// IssueBranch is the branch the run works on.
func (s *Space) IssueBranch() string { return s.branch() }

func (s *Space) branch() string {
	if s.Branch != "" {
		return s.Branch
	}
	return fmt.Sprintf("switchboard/issue-%d", s.Number)
}

func (s *Space) base() string { return "origin/" + s.Base }

func (s *Space) git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string(nil), s.Env...), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// Prepare fetches the base branch and returns the worktree, creating it from the base branch on first use.
func (s *Space) Prepare(ctx context.Context) (string, error) {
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
		return dir, s.clearPlaceholders(ctx, dir)
	}
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, s.Repo, nil, "rev-parse", "-q", "--verify", "refs/heads/"+s.branch()); err == nil {
		_, err = s.git(ctx, s.Repo, nil, "worktree", "add", "-q", dir, s.branch())
		return dir, err
	}
	// --no-track: the upstream would be written to .git/config, which a running sandbox of another run may hold
	// locked (#128); the push names its refspec and needs none.
	_, err = s.git(ctx, s.Repo, nil, "worktree", "add", "-q", "--no-track", "-b", s.branch(), dir, s.base())
	return dir, err
}

// isPlaceholder reports whether fi looks like what Claude Code's sandbox puts at a path it denies writes to: an
// empty regular file nobody may write. The sandbox removes it when the command ends; a run killed before that
// leaves it behind (#128).
func isPlaceholder(fi fs.FileInfo) bool {
	return fi.Mode().IsRegular() && fi.Size() == 0 && fi.Mode().Perm()&0o222 == 0
}

// placeholderDirs are where the sandbox puts its placeholders in a worktree, relative to it.
var placeholderDirs = []string{".", ".claude"}

// clearPlaceholders removes the sandbox placeholders a killed run left in the worktree dir: the files in
// placeholderDirs that isPlaceholder matches and git does not track. Only one run of an issue goes at a time, so
// when the run prepares, no running sandbox owns a placeholder in its worktree.
func (s *Space) clearPlaceholders(ctx context.Context, dir string) error {
	var found []string
	for _, sub := range placeholderDirs {
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			if fi, err := e.Info(); err == nil && isPlaceholder(fi) {
				found = append(found, filepath.ToSlash(filepath.Join(sub, e.Name())))
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	tracked, err := s.git(ctx, dir, nil, append([]string{"ls-files", "--"}, found...)...)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, f := range strings.Split(tracked, "\n") {
		keep[f] = true
	}
	for _, f := range found {
		if keep[f] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ClearConfigLock removes the config.lock of the clone repo when it is a sandbox placeholder, and reports whether
// it did. Call it only when no run uses the clone: the placeholder of a running sandbox is what keeps that sandbox
// from writing the clone's config.
func ClearConfigLock(ctx context.Context, repo string) (bool, error) {
	s := &Space{Repo: repo}
	common, err := s.git(ctx, repo, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return false, err
	}
	lock := filepath.Join(common, "config.lock")
	fi, err := os.Lstat(lock)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !isPlaceholder(fi) {
		return false, nil
	}
	if err := os.Remove(lock); err != nil {
		return false, err
	}
	return true, nil
}

// rootClaudeConfig are the paths at the root of the worktree Claude Code reads its project configuration and
// instructions from; nestedClaudeConfig the ones it also reads in any directory below.
var (
	rootClaudeConfig   = []string{".claude", ".mcp.json", "CLAUDE.md", "AGENTS.md"}
	nestedClaudeConfig = []string{":(glob)**/CLAUDE.md", ":(glob)**/AGENTS.md", ":(glob)**/.claude/**"}
)

// CheckClaudeConfig fails when the worktree's Claude Code configuration differs from the commit the issue branch
// forked from the base branch (the merge base of HEAD and origin/<base>): changed, committed on the issue branch, or
// present but untracked. At the root, ignored files count too; below it, ignored files are left out, so that what a
// package manager unpacks (node_modules/x/AGENTS.md) does not stop every run. ADR-018.
//
// The merge base, not the tip of the base branch, is what the worktree is compared with: the base branch may change its
// configuration after the worktree was made, and that must not keep the issue from running again. The configuration
// at the merge base was committed by a maintainer, too.
func (s *Space) CheckClaudeConfig(ctx context.Context) error {
	dir := s.Dir()
	fork, err := s.git(ctx, dir, nil, "merge-base", "HEAD", s.base())
	if err != nil {
		return err
	}
	all := append(append([]string(nil), rootClaudeConfig...), nestedClaudeConfig...)
	changed, err := s.git(ctx, dir, nil, append([]string{"diff", "--no-renames", "--name-only", fork, "--"}, all...)...)
	if err != nil {
		return err
	}
	untracked, err := s.git(ctx, dir, nil, append([]string{"ls-files", "--others", "--"}, rootClaudeConfig...)...)
	if err != nil {
		return err
	}
	nested, err := s.git(ctx, dir, nil, append([]string{"ls-files", "--others", "--exclude-standard", "--"}, nestedClaudeConfig...)...)
	if err != nil {
		return err
	}
	files := nonEmpty(strings.Split(changed+"\n"+untracked+"\n"+nested, "\n"))
	if len(files) > 0 {
		return fmt.Errorf("the Claude Code configuration differs from %s (the fork point of %s): %s", shortSHA(fork), s.base(), strings.Join(files, ", "))
	}
	return nil
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func nonEmpty(xs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, x := range xs {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// protected are the paths, from the root, a run must not change: directories end with a slash.
var protected = []string{".github/workflows/", ".gitlab-ci.yml", ".claude/", ".mcp.json", "CLAUDE.md", "AGENTS.md"}

// protectedFiles and protectedDirs are protected at any depth: Claude Code reads them in every directory.
var (
	protectedFiles = []string{"CLAUDE.md", "AGENTS.md"}
	protectedDirs  = []string{".claude"}
)

func isProtected(path string, extra []string) bool {
	for _, p := range append(append([]string(nil), protected...), extra...) {
		if path == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(path, p)) {
			return true
		}
	}
	elems := strings.Split(path, "/")
	if slices.Contains(protectedFiles, elems[len(elems)-1]) {
		return true
	}
	for _, e := range elems[:len(elems)-1] {
		if slices.Contains(protectedDirs, e) {
			return true
		}
	}
	return false
}

// secretPatterns match tokens and private keys.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
}

// HasSecret reports whether s contains something that looks like a token or a private key.
func HasSecret(s string) bool {
	for _, p := range secretPatterns {
		if p.MatchString(s) {
			return true
		}
	}
	return false
}

// credentialsInURL matches the user and password of a URL; privateKey a whole private key block.
var (
	credentialsInURL = regexp.MustCompile(`://[^/@\s]+@`)
	privateKey       = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`)
)

// Redact replaces what looks like a token, a private key, or the credentials of a URL in s with [redacted], so that
// s may be posted or handed to claude.
func Redact(s string) string {
	s = privateKey.ReplaceAllString(s, "[redacted]")
	s = credentialsInURL.ReplaceAllString(s, "://[redacted]@")
	for _, p := range secretPatterns {
		s = p.ReplaceAllString(s, "[redacted]")
	}
	return s
}

// CheckOutput returns the reasons the issue branch must not be pushed: it is not the issue branch, it has no
// commit ahead of the base, it changes a protected path, or a diff, a commit message or one of texts contains a
// secret. A problem names the file or the text by its position, never the secret itself.
func (s *Space) CheckOutput(ctx context.Context, extraProtected, texts []string) ([]string, error) {
	dir := s.Dir()
	var problems []string
	cur, err := s.git(ctx, dir, nil, "branch", "--show-current")
	if err != nil {
		return nil, err
	}
	if cur != s.branch() {
		problems = append(problems, fmt.Sprintf("the worktree is on %q, not on %s", cur, s.branch()))
	}
	ahead, err := s.git(ctx, dir, nil, "rev-list", "--count", s.base()+"..HEAD")
	if err != nil {
		return nil, err
	}
	if n, _ := strconv.Atoi(ahead); n == 0 {
		problems = append(problems, fmt.Sprintf("there is no commit ahead of %s", s.base()))
		return problems, nil
	}
	// --no-renames: a rename is listed as its old path and its new path, so moving a protected file out of a
	// protected path is caught too.
	names, err := s.git(ctx, dir, nil, "diff", "--no-renames", "--name-only", s.base()+"...HEAD")
	if err != nil {
		return nil, err
	}
	for _, f := range nonEmpty(strings.Split(names, "\n")) {
		if isProtected(f, extraProtected) {
			problems = append(problems, fmt.Sprintf("the change touches the protected path %s", f))
		}
		if strings.HasPrefix(f, ScreenshotDir+"/") {
			problems = append(problems, fmt.Sprintf("the change commits %s; images in %s/ are attached to the issue and must not be committed", f, ScreenshotDir))
		}
		diff, err := s.git(ctx, dir, nil, "diff", s.base()+"...HEAD", "--", f)
		if err != nil {
			return nil, err
		}
		if HasSecret(addedLines(diff)) {
			problems = append(problems, fmt.Sprintf("%s adds what looks like a secret", f))
		}
	}
	msgs, err := s.git(ctx, dir, nil, "log", "--format=%B", s.base()+"..HEAD")
	if err != nil {
		return nil, err
	}
	if HasSecret(msgs) {
		problems = append(problems, "a commit message contains what looks like a secret")
	}
	for i, t := range texts {
		if HasSecret(t) {
			problems = append(problems, fmt.Sprintf("text %d to be posted contains what looks like a secret", i+1))
		}
	}
	return problems, nil
}

func addedLines(diff string) string {
	var b strings.Builder
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			b.WriteString(l[1:])
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// askpassScript answers git's credential prompts: user (x-access-token when empty) for the user name, and
// SWITCHBOARD_GIT_TOKEN for the password.
func askpassScript(user string) string {
	if user == "" {
		user = "x-access-token"
	}
	return "#!/bin/sh\ncase \"$1\" in\nUsername*) echo " + user + " ;;\n*) printf '%s\\n' \"$SWITCHBOARD_GIT_TOKEN\" ;;\nesac\n"
}

// Push pushes the issue branch, and only that branch, to origin. Pushing the base branch is refused.
func (s *Space) Push(ctx context.Context) error {
	b := s.branch()
	if b == s.Base || b == "main" || b == "master" {
		return fmt.Errorf("refusing to push %s: switchboard pushes only issue branches", b)
	}
	env, cleanup, err := s.authEnv()
	if err != nil {
		return err
	}
	defer cleanup()
	cmd := exec.CommandContext(ctx, "git", "push", "-q", "origin", "refs/heads/"+b+":refs/heads/"+b)
	cmd.Dir = s.Dir()
	cmd.Env = append(append([]string(nil), s.Env...), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		o := strings.TrimSpace(string(out))
		return &PushError{Kind: ClassifyPush(o), Output: o, err: err}
	}
	return nil
}

// FetchIssueBranch fetches the issue branch of origin into origin/<branch>, for a fix run to merge.
func (s *Space) FetchIssueBranch(ctx context.Context) error {
	env, cleanup, err := s.authEnv()
	if err != nil {
		return err
	}
	defer cleanup()
	defer s.lockClone()()
	b := s.branch()
	_, err = s.git(ctx, s.Repo, env, "fetch", "-q", "origin", "+refs/heads/"+b+":refs/remotes/origin/"+b)
	return err
}

// authEnv is the environment that offers Token to git through GIT_ASKPASS, for fetch and push over https; nil
// without a token. cleanup removes the askpass script.
func (s *Space) authEnv() (env []string, cleanup func(), err error) {
	if s.Token == "" {
		return nil, func() {}, nil
	}
	tmp, err := os.MkdirTemp("", "switchboard-askpass-")
	if err != nil {
		return nil, nil, err
	}
	script := filepath.Join(tmp, "askpass")
	if err := os.WriteFile(script, []byte(askpassScript(s.TokenUser)), 0o700); err != nil {
		os.RemoveAll(tmp)
		return nil, nil, err
	}
	return []string{"GIT_ASKPASS=" + script, "SWITCHBOARD_GIT_TOKEN=" + s.Token, "GIT_TERMINAL_PROMPT=0"}, func() { os.RemoveAll(tmp) }, nil
}

// ErrUncommitted reports a worktree with changes that are not committed; Remove leaves it alone.
var ErrUncommitted = errors.New("the worktree has uncommitted changes")

// Remove deletes the worktree and the local issue branch, and reports whether there was a worktree. A worktree with
// uncommitted changes is kept (ErrUncommitted). The branch on origin is not touched.
func (s *Space) Remove(ctx context.Context) (bool, error) {
	dir := s.Dir()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return false, nil
	}
	out, err := s.git(ctx, dir, nil, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	if out != "" {
		return false, ErrUncommitted
	}
	defer s.lockClone()()
	if _, err := s.git(ctx, s.Repo, nil, "worktree", "remove", dir); err != nil {
		return false, err
	}
	if _, err := s.git(ctx, s.Repo, nil, "branch", "-D", s.branch()); err != nil {
		return true, err
	}
	return true, nil
}

// Head returns the commit the worktree is on.
func (s *Space) Head(ctx context.Context) (string, error) {
	return s.git(ctx, s.Dir(), nil, "rev-parse", "HEAD")
}

// BaseFile returns the content of the file path (from the repository's root) at the base branch as last fetched, and
// whether the base branch has that file. It reads the clone's origin/<base>, never the worktree: what an issue branch
// changed, added or left uncommitted does not show.
func (s *Space) BaseFile(ctx context.Context, path string) ([]byte, bool, error) {
	spec := s.base() + ":" + path
	kind, err := s.git(ctx, s.Repo, nil, "cat-file", "-t", spec)
	if err != nil {
		if _, rerr := s.git(ctx, s.Repo, nil, "rev-parse", "-q", "--verify", s.base()+"^{commit}"); rerr != nil {
			return nil, false, rerr // the base branch itself cannot be read
		}
		return nil, false, nil
	}
	if kind != "blob" {
		return nil, false, nil
	}
	cmd := exec.CommandContext(ctx, "git", "cat-file", "blob", spec)
	cmd.Dir = s.Repo
	cmd.Env = append([]string(nil), s.Env...)
	out, err := cmd.Output()
	if err != nil {
		return nil, false, fmt.Errorf("git cat-file blob %s: %w", spec, err)
	}
	return out, true, nil
}

// Restore puts the worktree back on head with no changes and no untracked files, and reports whether there was
// anything to undo. Ignored files are left alone.
func (s *Space) Restore(ctx context.Context, head string) (bool, error) {
	now, err := s.Head(ctx)
	if err != nil {
		return false, err
	}
	status, err := s.git(ctx, s.Dir(), nil, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return false, err
	}
	if now == head && status == "" {
		return false, nil
	}
	if _, err := s.git(ctx, s.Dir(), nil, "reset", "-q", "--hard", head); err != nil {
		return true, err
	}
	if _, err := s.git(ctx, s.Dir(), nil, "clean", "-q", "-d", "-f"); err != nil {
		return true, err
	}
	return true, nil
}
