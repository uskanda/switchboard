package gitlab

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/uskanda/switchboard/internal/forge"
)

// GitLab names the commit a merge put on the target branch in one of three places, by how the project merges: the
// merge commit, the squash commit of a fast-forward merge, or the head of the merge request itself.
func TestMergedCommitIsTheCommitTheMergePutOnTheTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		mr   map[string]any
		want string
	}{
		"a merge commit":                  {map[string]any{"state": "merged", "sha": "abc", "merge_commit_sha": "m1", "squash_commit_sha": nil}, "m1"},
		"a squash under a merge commit":   {map[string]any{"state": "merged", "sha": "abc", "merge_commit_sha": "m1", "squash_commit_sha": "s1"}, "m1"},
		"a squash merged by fast-forward": {map[string]any{"state": "merged", "sha": "abc", "merge_commit_sha": nil, "squash_commit_sha": "s1"}, "s1"},
		"a fast-forward":                  {map[string]any{"state": "merged", "sha": "abc", "merge_commit_sha": nil, "squash_commit_sha": nil}, "abc"},
	} {
		s, c := newServer(t)
		s.on("GET "+proj+"/merge_requests/9", jsonReply(tc.mr))
		got, err := c.MergedCommit(ctx, "nas/tools", "sb", 9)
		if err != nil || got != tc.want {
			t.Errorf("%s: MergedCommit = %q, %v, want %q", name, got, err, tc.want)
		}
	}
}

func TestMergedCommitOfAMergeRequestThatIsNotMergedIsAnError(t *testing.T) {
	for _, state := range []string{"opened", "closed", "locked"} {
		s, c := newServer(t)
		s.on("GET "+proj+"/merge_requests/9", jsonReply(map[string]any{"state": state, "sha": "abc"}))
		if got, err := c.MergedCommit(ctx, "nas/tools", "sb", 9); got != "" || !errors.Is(err, forge.ErrNotMerged) {
			t.Errorf("%s: MergedCommit = %q, %v, want ErrNotMerged", state, got, err)
		}
	}
}

// A merge request has notes of its own; they are not the notes of the issue with the same number.
func TestNoteChangeRequestPostsANoteOnTheMergeRequest(t *testing.T) {
	s, c := newServer(t)
	s.on("POST "+proj+"/merge_requests/9/notes", jsonReply(map[string]any{"id": 77}))
	if err := c.NoteChangeRequest(ctx, "nas/tools", "sb", 9, "merged by the gate"); err != nil {
		t.Fatal(err)
	}
	if b := s.body(0); b["body"] != "merged by the gate" {
		t.Fatalf("body = %v", b)
	}
}

// The commits of a branch since a time: GitLab filters by the committed date and gives the newest first, with the
// commits a merge commit brought among them. Every page is read.
func TestCommitsSinceListsTheCommitsOfTheBranchSinceATime(t *testing.T) {
	s, c := newServer(t)
	s.on("GET "+proj+"/repository/commits", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("ref_name") != "release/1.x" || q.Get("since") != "2026-11-01T08:00:00Z" || q.Get("per_page") != "100" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if q.Get("page") == "2" {
			jsonReply([]map[string]any{{"id": "c1", "message": "first\n"}})(w, r)
			return
		}
		q.Set("page", "2")
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s/repository/commits?%s>; rel="next"`, r.Host, proj, q.Encode()))
		jsonReply([]map[string]any{
			{"id": "c3", "title": "Revert \"add c\"", "message": "Revert \"add c\"\n\nThis reverts commit abc.\n"},
			{"id": "c2", "message": "second\n"},
		})(w, r)
	})
	got, more, err := c.CommitsSince(ctx, "nas/tools", "sb", "release/1.x", time.Date(2026, 11, 1, 17, 0, 0, 0, time.FixedZone("JST", 9*3600)))
	if err != nil || more || len(got) != 3 {
		t.Fatalf("CommitsSince = %+v, %v, %v", got, more, err)
	}
	if got[0] != (forge.Commit{SHA: "c3", Message: "Revert \"add c\"\n\nThis reverts commit abc.\n"}) || got[2].SHA != "c1" {
		t.Fatalf("commits = %+v", got)
	}
}

// A branch with more commits since the time than the gate reads: it stops, and says that more were left.
func TestCommitsSinceStopsAtItsLimit(t *testing.T) {
	s, c := newServer(t)
	pages := 0
	s.on("GET "+proj+"/repository/commits", func(w http.ResponseWriter, r *http.Request) {
		pages++
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s/repository/commits?ref_name=main&page=%d>; rel="next"`, r.Host, proj, pages+1))
		jsonReply([]map[string]any{{"id": fmt.Sprintf("c%d", pages), "message": "m"}})(w, r)
	})
	got, more, err := c.CommitsSince(ctx, "nas/tools", "sb", "main", time.Unix(0, 0))
	if err != nil || !more || pages != forge.CommitPages || len(got) != forge.CommitPages {
		t.Fatalf("CommitsSince = %d commits over %d pages, more %v, %v; want %d pages and more", len(got), pages, more, err, forge.CommitPages)
	}
}
