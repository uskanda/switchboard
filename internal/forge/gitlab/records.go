package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/uskanda/switchboard/internal/forge"
)

var _ forge.MergeRecords = (*Client)(nil)

// MergedCommit implements forge.MergeRecords. GitLab names the commit by how the project merges: merge_commit_sha
// for a merge commit, squash_commit_sha for a squash merged by fast-forward, and neither for a plain fast-forward,
// which leaves the head of the merge request itself at the head of the target.
func (c *Client) MergedCommit(ctx context.Context, owner, repo string, number int) (string, error) {
	var m struct {
		State  string `json:"state"`
		SHA    string `json:"sha"`
		Merge  string `json:"merge_commit_sha"`
		Squash string `json:"squash_commit_sha"`
	}
	path := fmt.Sprintf("%s/merge_requests/%d", project(owner, repo), number)
	if _, err := c.do(ctx, http.MethodGet, c.url(path, nil), nil, &m); err != nil {
		return "", err
	}
	switch {
	case m.State != "merged":
		return "", fmt.Errorf("gitlab: merge request !%d: %w", number, forge.ErrNotMerged)
	case m.Merge != "":
		return m.Merge, nil
	case m.Squash != "":
		return m.Squash, nil
	}
	return m.SHA, nil
}

// NoteChangeRequest implements forge.MergeRecords.
func (c *Client) NoteChangeRequest(ctx context.Context, owner, repo string, number int, body string) error {
	path := fmt.Sprintf("%s/merge_requests/%d/notes", project(owner, repo), number)
	_, err := c.do(ctx, http.MethodPost, c.url(path, nil), map[string]any{"body": body}, nil)
	return err
}

// CommitsSince implements forge.MergeRecords. GitLab filters the commits of a branch by the committed date and lists
// the newest first (V77).
func (c *Client) CommitsSince(ctx context.Context, owner, repo, branch string, since time.Time) ([]forge.Commit, bool, error) {
	q := url.Values{"ref_name": {branch}, "since": {since.UTC().Format(time.RFC3339)}, "per_page": {"100"}}
	var out []forge.Commit
	more, err := pages(ctx, c, c.url(project(owner, repo)+"/repository/commits", q), forge.CommitPages, func(p []struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	}) {
		for _, x := range p {
			out = append(out, forge.Commit{SHA: x.ID, Message: x.Message})
		}
	})
	if err != nil {
		return nil, false, err
	}
	return out, more, nil
}
