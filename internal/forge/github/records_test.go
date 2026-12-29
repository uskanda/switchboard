package github

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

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

// The commits of a branch since a time: GitHub filters by the committer's date and gives the newest first, with the
// commits a merge commit brought among them. Every page is read.
func TestCommitsSinceListsTheCommitsOfTheBranchSinceATime(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/commits", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("sha") != "release/1.x" || q.Get("since") != "2026-11-01T08:00:00Z" || q.Get("per_page") != "100" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if q.Get("page") == "2" {
			jsonReply([]map[string]any{{"sha": "c1", "commit": map[string]any{"message": "first"}}})(w, r)
			return
		}
		q.Set("page", "2")
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/o/r/commits?%s>; rel="next"`, r.Host, q.Encode()))
		jsonReply([]map[string]any{
			{"sha": "c3", "commit": map[string]any{"message": "Revert \"Merge pull request #9\"\n\nThis reverts commit m2, reversing\nchanges made to m1."}},
			{"sha": "c2", "commit": map[string]any{"message": "second"}},
		})(w, r)
	})
	got, more, err := c.CommitsSince(ctx, "o", "r", "release/1.x", time.Date(2026, 11, 1, 17, 0, 0, 0, time.FixedZone("JST", 9*3600)))
	if err != nil || more || len(got) != 3 {
		t.Fatalf("CommitsSince = %+v, %v, %v", got, more, err)
	}
	if got[0].SHA != "c3" || !strings.Contains(got[0].Message, "This reverts commit m2, reversing\nchanges made to m1.") || got[2] != (forge.Commit{SHA: "c1", Message: "first"}) {
		t.Fatalf("commits = %+v", got)
	}
}

// A branch with more commits since the time than the gate reads: it stops, and says that more were left.
func TestCommitsSinceStopsAtItsLimit(t *testing.T) {
	s, c := newServer(t)
	pages := 0
	s.on("GET /repos/o/r/commits", func(w http.ResponseWriter, r *http.Request) {
		pages++
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/o/r/commits?sha=main&page=%d>; rel="next"`, r.Host, pages+1))
		jsonReply([]map[string]any{{"sha": fmt.Sprintf("c%d", pages), "commit": map[string]any{"message": "m"}}})(w, r)
	})
	got, more, err := c.CommitsSince(ctx, "o", "r", "main", time.Unix(0, 0))
	if err != nil || !more || pages != forge.CommitPages || len(got) != forge.CommitPages {
		t.Fatalf("CommitsSince = %d commits over %d pages, more %v, %v; want %d pages and more", len(got), pages, more, err, forge.CommitPages)
	}
}
