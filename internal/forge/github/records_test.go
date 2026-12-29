package github

import (
	"errors"
	"strings"
	"testing"

	"github.com/uskanda/switchboard/internal/forge"
)

func TestMergedCommitIsTheCommitGitHubNamesOnAMergedPull(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/pulls/5", jsonReply(map[string]any{"state": "closed", "merged": true, "merge_commit_sha": "m1",
		"head": map[string]any{"sha": "abc"}}))
	got, err := c.MergedCommit(ctx, "o", "r", 5)
	if err != nil || got != "m1" {
		t.Fatalf("MergedCommit = %q, %v, want m1", got, err)
	}
}

// merge_commit_sha of an open pull request is GitHub's test merge, which is on no branch: it is not handed out.
func TestMergedCommitOfAPullThatIsNotMergedIsAnError(t *testing.T) {
	for name, pr := range map[string]map[string]any{
		"open":   {"state": "open", "merged": false, "merge_commit_sha": "test-merge"},
		"closed": {"state": "closed", "merged": false, "merge_commit_sha": "test-merge"},
	} {
		s, c := newServer(t)
		s.on("GET /repos/o/r/pulls/5", jsonReply(pr))
		if got, err := c.MergedCommit(ctx, "o", "r", 5); err == nil || got != "" || !errors.Is(err, forge.ErrNotMerged) {
			t.Errorf("%s: MergedCommit = %q, %v, want ErrNotMerged", name, got, err)
		}
	}
}

func TestMergedCommitOfAMergedPullWithoutACommitIsEmpty(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/pulls/5", jsonReply(map[string]any{"state": "closed", "merged": true, "merge_commit_sha": nil}))
	if got, err := c.MergedCommit(ctx, "o", "r", 5); err != nil || got != "" {
		t.Fatalf("MergedCommit = %q, %v, want none and no error", got, err)
	}
}

// A pull request takes its comments as an issue does.
func TestNoteChangeRequestPostsACommentOnThePull(t *testing.T) {
	s, c := newServer(t)
	s.on("POST /repos/o/r/issues/5/comments", jsonReply(map[string]any{"id": 77}))
	if err := c.NoteChangeRequest(ctx, "o", "r", 5, "merged by the gate"); err != nil {
		t.Fatal(err)
	}
	if len(s.bodies) != 1 || !strings.Contains(s.bodies[0], `"body":"merged by the gate"`) {
		t.Fatalf("bodies = %v", s.bodies)
	}
}
