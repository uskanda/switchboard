package github

import (
	"context"
	"fmt"
	"net/http"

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
