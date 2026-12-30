package gitlab

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/uskanda/switchboard/internal/forge"
)

// diff is one entry of the diffs of a merge request.
func diff(oldPath, newPath, aMode, bMode, text string) map[string]any {
	return map[string]any{"old_path": oldPath, "new_path": newPath, "a_mode": aMode, "b_mode": bMode, "diff": text,
		"new_file": aMode == "0", "deleted_file": bMode == "0", "renamed_file": oldPath != newPath,
		"collapsed": false, "too_large": false, "generated_file": false}
}

// with returns d with key set to value.
func with(d map[string]any, key string, value any) map[string]any {
	d[key] = value
	return d
}

// changeOf serves merge request 9, targeting main at head h1, with count as its changes_count and the diffs.
func changeOf(s *server, count any, diffs ...map[string]any) {
	s.on("GET "+proj+"/merge_requests/9", jsonReply(map[string]any{"iid": 9, "target_branch": "main", "sha": "h1", "changes_count": count}))
	s.on("GET "+proj+"/merge_requests/9/diffs", jsonReply(diffs))
}

func TestChangeRequestFilesReadsTheBaseTheFilesAndTheirModes(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, "6",
		diff("a.go", "a.go", "100644", "100644", "@@ -1,3 +1,4 @@\n one\n-two\n+2\n+3\n three\n\\ No newline at end of file\n"),
		diff("old/b.go", "new/b.go", "100644", "100755", ""),
		diff("docs/link", "docs/link", "0", "120000", "@@ -0,0 +1 @@\n+target\n"),
		diff("gone", "gone", "120000", "0", "@@ -1 +0,0 @@\n-target\n"),
		diff("vendor/lib", "vendor/lib", "160000", "160000", "@@ -1 +1 @@\n-Subproject commit a\n+Subproject commit b\n"),
		diff("logo.png", "logo.png", "0", "100644", "Binary files /dev/null and b/logo.png differ\n"))
	got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9)
	if err != nil {
		t.Fatal(err)
	}
	want := &forge.ChangeSet{Base: "main", Head: "h1", Files: []forge.ChangedFile{
		{Path: "a.go", Added: 2, Removed: 1},
		{Path: "new/b.go", Previous: "old/b.go"},
		{Path: "docs/link", Added: 1, Special: true},
		{Path: "gone", Removed: 1, Special: true},
		{Path: "vendor/lib", Added: 1, Removed: 1, Special: true},
		{Path: "logo.png"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangeRequestFiles =\n%+v\nwant\n%+v", got, want)
	}
}

// Lines of a file's content that start with the marks of a diff header are counted as lines: the diff of an entry
// starts at its first hunk.
func TestChangeRequestFilesCountsOnlyTheLinesOfHunks(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, "1", diff("x", "x", "100644", "100644", "@@ -1,2 +1,2 @@\n--- a\n+++ b\n@@ -9 +9 @@ func\n-old\n+new\n"))
	got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9)
	if err != nil || len(got.Files) != 1 || got.Files[0].Added != 2 || got.Files[0].Removed != 2 {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want 2 added and 2 removed", got, err)
	}
}

func TestChangeRequestFilesFollowsThePages(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, "2")
	s.on("GET "+proj+"/merge_requests/9/diffs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("page") == "2" {
			jsonReply([]map[string]any{diff("b", "b", "0", "100644", "@@ -0,0 +1 @@\n+b\n")})(w, r)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s/merge_requests/9/diffs?per_page=100&page=2>; rel="next"`, r.Host, proj))
		jsonReply([]map[string]any{diff("a", "a", "0", "100644", "@@ -0,0 +1 @@\n+a\n")})(w, r)
	})
	got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9)
	if err != nil || len(got.Files) != 2 || got.Files[1].Path != "b" {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want both pages", got, err)
	}
}

// A merge request GitLab counted no changes in has none.
func TestChangeRequestFilesOfAnEmptyMergeRequest(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, "0")
	got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9)
	if err != nil || got == nil || len(got.Files) != 0 || got.Base != "main" {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want no files", got, err)
	}
}

// While GitLab prepares the diff of a new merge request it gives no count and no diffs: that is no empty list.
func TestChangeRequestFilesOfAMergeRequestGitLabHasNotCountedYet(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, nil)
	got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9)
	if !errors.Is(err, forge.ErrIncomplete) || got != nil {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want ErrIncomplete and no list", got, err)
	}
}

// A GitLab that does not say whether it left a diff out (no collapsed, no too_large) may have: an entry without a
// diff is then no count of lines. One that says so is believed: a rename has no diff.
func TestChangeRequestFilesOfAGitLabThatDoesNotSayWhatItLeftOut(t *testing.T) {
	old := func(d map[string]any) map[string]any {
		delete(d, "collapsed")
		delete(d, "too_large")
		return d
	}
	s, c := newServer(t)
	changeOf(s, "1", old(diff("big.sql", "big.sql", "100644", "100644", "")))
	if got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9); !errors.Is(err, forge.ErrIncomplete) || got != nil {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want ErrIncomplete for a diff that may be left out", got, err)
	}
	s, c = newServer(t)
	changeOf(s, "1", old(diff("a.go", "a.go", "100644", "100644", "@@ -1 +1 @@\n-a\n+b\n")))
	if got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9); err != nil || len(got.Files) != 1 || got.Files[0].Added != 1 {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want the file with its diff", got, err)
	}
}

// A merge request GitLab still prepares is not ready to be judged.
func TestChangeRequestHeadOfAMergeRequestInPreparation(t *testing.T) {
	s, c := newServer(t)
	s.on("GET "+proj+"/merge_requests/9", jsonReply(map[string]any{"state": "opened", "sha": "h1", "target_branch": "main", "detailed_merge_status": "preparing"}))
	st, err := c.ChangeRequestHead(ctx, "nas/tools", "sb", 9)
	if err != nil || !st.Computing {
		t.Fatalf("ChangeRequestHead = %+v, %v; want one GitLab still computes", st, err)
	}
}

// What GitLab gives only in part is no list: more changes than it lists, a diff it left out, a mode it did not say.
func TestChangeRequestFilesRefusesAnIncompleteAnswer(t *testing.T) {
	plain := func() map[string]any { return diff("a.go", "a.go", "100644", "100644", "@@ -1 +1 @@\n-a\n+b\n") }
	for name, serve := range map[string]func(s *server){
		"a count over the limit":        func(s *server) { changeOf(s, "1000+", plain()) },
		"fewer diffs than changes":      func(s *server) { changeOf(s, "2", plain()) },
		"a diff left out as too large":  func(s *server) { changeOf(s, "1", with(plain(), "too_large", true)) },
		"a collapsed diff":              func(s *server) { changeOf(s, "1", with(plain(), "collapsed", true)) },
		"a diff without the mode after": func(s *server) { changeOf(s, "1", with(plain(), "b_mode", "")) },
		"a diff without the mode before": func(s *server) {
			changeOf(s, "1", with(plain(), "a_mode", nil))
		},
		"a diff without a path": func(s *server) { changeOf(s, "1", with(plain(), "new_path", "")) },
		"no target branch": func(s *server) {
			changeOf(s, "1", plain())
			s.on("GET "+proj+"/merge_requests/9", jsonReply(map[string]any{"iid": 9, "sha": "h1", "changes_count": "1"}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := newServer(t)
			serve(s)
			got, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9)
			if !errors.Is(err, forge.ErrIncomplete) || got != nil {
				t.Fatalf("ChangeRequestFiles = %+v, %v; want ErrIncomplete and no list", got, err)
			}
		})
	}
}

func TestChangeRequestFilesOfAMissingMergeRequest(t *testing.T) {
	_, c := newServer(t)
	if _, err := c.ChangeRequestFiles(ctx, "nas/tools", "sb", 9); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

const rulesFile = proj + "/repository/files/.claude%2Fmerge-rules.json"

func TestBranchFileReadsTheFileOfTheBranch(t *testing.T) {
	s, c := newServer(t)
	body := `{"notes":["a"]}`
	s.on("GET "+rulesFile, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ref") != "release/1" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		jsonReply(map[string]any{"file_name": "merge-rules.json", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(body))})(w, r)
	})
	got, found, err := c.BranchFile(ctx, "nas/tools", "sb", "release/1", ".claude/merge-rules.json")
	if err != nil || !found || string(got) != body {
		t.Fatalf("BranchFile = %q, %v, %v", got, found, err)
	}
}

func notFound(message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": message})
	}
}

func TestBranchFileOfAMissingFile(t *testing.T) {
	s, c := newServer(t)
	s.on("GET "+rulesFile, notFound("404 File Not Found"))
	got, found, err := c.BranchFile(ctx, "nas/tools", "sb", "main", ".claude/merge-rules.json")
	if err != nil || found || got != nil {
		t.Fatalf("BranchFile = %q, %v, %v; want no file and no error", got, found, err)
	}
}

// Only GitLab's answer that the file is missing counts as a missing file: a project or a branch the token does not
// see, or a file GitLab does not hand over as base64, is an error.
func TestBranchFileRefusesWhatIsNoMissingFile(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"a project that is not found": notFound("404 Project Not Found"),
		"a commit that is not found":  notFound("404 Commit Not Found"),
		"another encoding":            jsonReply(map[string]any{"encoding": "text", "content": "{}"}),
		"broken base64":               jsonReply(map[string]any{"encoding": "base64", "content": "@@"}),
	} {
		t.Run(name, func(t *testing.T) {
			s, c := newServer(t)
			s.on("GET "+rulesFile, h)
			got, found, err := c.BranchFile(ctx, "nas/tools", "sb", "main", ".claude/merge-rules.json")
			if err == nil || found || got != nil {
				t.Fatalf("BranchFile = %q, %v, %v; want an error", got, found, err)
			}
		})
	}
}

// The base a change request targets comes with its state: the gate holds one that targets another branch.
func TestChangeRequestHeadNamesTheBase(t *testing.T) {
	s, c := newServer(t)
	s.on("GET "+proj+"/merge_requests/9", jsonReply(map[string]any{"state": "opened", "sha": "h1", "target_branch": "release/1"}))
	st, err := c.ChangeRequestHead(ctx, "nas/tools", "sb", 9)
	if err != nil || st.Base != "release/1" {
		t.Fatalf("ChangeRequestHead = %+v, %v; want the base release/1", st, err)
	}
}
