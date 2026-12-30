package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/uskanda/switchboard/internal/forge"
)

var _ forge.MergeRecords = (*Client)(nil)

// MergedCommit implements forge.MergeRecords. GitHub names the commit in merge_commit_sha, whatever the way it
// merged; on a pull request that is not merged the same field holds a test merge that is on no branch, so it is
// read only once merged is true.
func (c *Client) MergedCommit(ctx context.Context, owner, repo string, number int) (string, error) {
	var pr struct {
		Merged bool   `json:"merged"`
		Commit string `json:"merge_commit_sha"`
	}
	if _, err := c.do(ctx, http.MethodGet, c.url(fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number), nil), nil, &pr, nil); err != nil {
		return "", err
	}
	if !pr.Merged {
		return "", fmt.Errorf("github: pull request #%d: %w", number, forge.ErrNotMerged)
	}
	return pr.Commit, nil
}

// NoteChangeRequest implements forge.MergeRecords. A pull request takes its comments as an issue of the same number.
func (c *Client) NoteChangeRequest(ctx context.Context, owner, repo string, number int, body string) error {
	_, err := c.do(ctx, http.MethodPost, c.url(fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, repo, number), nil),
		map[string]any{"body": body}, nil, nil)
	return err
}

// CommitsSince implements forge.MergeRecords. GitHub filters the commits of a branch by the committer's date and
// lists the newest first (V77).
func (c *Client) CommitsSince(ctx context.Context, owner, repo, branch string, since time.Time) ([]forge.Commit, bool, error) {
	q := url.Values{"sha": {branch}, "since": {since.UTC().Format(time.RFC3339)}, "per_page": {"100"}}
	var out []forge.Commit
	u := c.url(fmt.Sprintf("/repos/%s/%s/commits", owner, repo), q)
	for n := 0; u != ""; n++ {
		if n == forge.CommitPages {
			return out, true, nil
		}
		var page []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		}
		resp, err := c.do(ctx, http.MethodGet, u, nil, &page, nil)
		if err != nil {
			return nil, false, err
		}
		for _, p := range page {
			out = append(out, forge.Commit{SHA: p.SHA, Message: p.Commit.Message})
		}
		u = ""
		if m := nextLink.FindStringSubmatch(resp.Header.Get("Link")); m != nil {
			u = m[1]
		}
	}
	return out, false, nil
}
