package gitlab

import (
	"errors"
	"testing"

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
