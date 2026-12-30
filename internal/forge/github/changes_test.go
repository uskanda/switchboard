package github

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/uskanda/switchboard/internal/forge"
)

// tree is a recursive tree answer: path and mode in pairs.
func tree(truncated bool, pathModes ...string) http.HandlerFunc {
	var entries []map[string]any
	for i := 0; i+1 < len(pathModes); i += 2 {
		entries = append(entries, map[string]any{"path": pathModes[i], "mode": pathModes[i+1]})
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("recursive") != "1" {
			http.Error(w, `{"message":"the tree was not asked for whole"}`, http.StatusBadRequest)
			return
		}
		jsonReply(map[string]any{"tree": entries, "truncated": truncated})(w, r)
	}
}

// changeOf serves pull request 5 of o/r, targeting main at head h1, forked at m1, with the files and the two trees.
func changeOf(s *server, count int, files []map[string]any, head, base http.HandlerFunc) {
	s.on("GET /repos/o/r/pulls/5", jsonReply(map[string]any{"number": 5, "changed_files": count,
		"base": map[string]any{"ref": "main", "sha": "stale"}, "head": map[string]any{"sha": "h1"}}))
	s.on("GET /repos/o/r/pulls/5/files", jsonReply(files))
	s.on("GET /repos/o/r/compare/main...h1", jsonReply(map[string]any{"merge_base_commit": map[string]any{"sha": "m1"}}))
	s.on("GET /repos/o/r/git/trees/h1", head)
	s.on("GET /repos/o/r/git/trees/m1", base)
}

func TestChangeRequestFilesReadsTheBaseTheFilesAndTheirModes(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, 5, []map[string]any{
		{"filename": "a.go", "status": "modified", "additions": 3, "deletions": 1},
		{"filename": "new/b.go", "previous_filename": "old/b.go", "status": "renamed", "additions": 2, "deletions": 0},
		{"filename": "docs/link", "status": "added", "additions": 1, "deletions": 0},
		{"filename": "gone", "status": "removed", "additions": 0, "deletions": 1},
		{"filename": "vendor/lib", "status": "modified", "additions": 1, "deletions": 1},
	},
		tree(false, "a.go", "100644", "new", "040000", "new/b.go", "100755", "docs/link", "120000", "vendor/lib", "160000"),
		tree(false, "a.go", "100644", "old/b.go", "100644", "gone", "120000", "vendor/lib", "160000"))
	got, err := c.ChangeRequestFiles(ctx, "o", "r", 5)
	if err != nil {
		t.Fatal(err)
	}
	want := &forge.ChangeSet{Base: "main", Head: "h1", Files: []forge.ChangedFile{
		{Path: "a.go", Added: 3, Removed: 1},
		{Path: "new/b.go", Previous: "old/b.go", Added: 2},
		{Path: "docs/link", Added: 1, Special: true},
		{Path: "gone", Removed: 1, Special: true},
		{Path: "vendor/lib", Added: 1, Removed: 1, Special: true},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangeRequestFiles =\n%+v\nwant\n%+v", got, want)
	}
}

// A file that stops being a symbolic link is special too: the mode before the change counts.
func TestChangeRequestFilesCountsTheModeBeforeTheChange(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, 1, []map[string]any{{"filename": "conf", "status": "modified", "additions": 1, "deletions": 1}},
		tree(false, "conf", "100644"), tree(false, "conf", "120000"))
	got, err := c.ChangeRequestFiles(ctx, "o", "r", 5)
	if err != nil || len(got.Files) != 1 || !got.Files[0].Special {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want the file special", got, err)
	}
}

func TestChangeRequestFilesFollowsThePages(t *testing.T) {
	s, c := newServer(t)
	changeOf(s, 2, nil, tree(false, "a", "100644", "b", "100644"), tree(false))
	s.on("GET /repos/o/r/pulls/5/files", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("page") == "2" {
			jsonReply([]map[string]any{{"filename": "b", "status": "added", "additions": 1}})(w, r)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/o/r/pulls/5/files?per_page=100&page=2>; rel="next"`, r.Host))
		jsonReply([]map[string]any{{"filename": "a", "status": "added", "additions": 1}})(w, r)
	})
	got, err := c.ChangeRequestFiles(ctx, "o", "r", 5)
	if err != nil || len(got.Files) != 2 || got.Files[1].Path != "b" {
		t.Fatalf("ChangeRequestFiles = %+v, %v; want both pages", got, err)
	}
}

// What GitHub gives only in part is no list: the files beyond its limit, a tree it cut short, a file no tree names.
func TestChangeRequestFilesRefusesAnIncompleteAnswer(t *testing.T) {
	one := []map[string]any{{"filename": "a.go", "status": "modified", "additions": 1, "deletions": 1}}
	for name, serve := range map[string]func(s *server){
		"fewer files than the pull request counts": func(s *server) {
			changeOf(s, 3001, one, tree(false, "a.go", "100644"), tree(false, "a.go", "100644"))
		},
		"a head tree cut short": func(s *server) {
			changeOf(s, 1, one, tree(true, "a.go", "100644"), tree(false, "a.go", "100644"))
		},
		"a base tree cut short": func(s *server) {
			changeOf(s, 1, one, tree(false, "a.go", "100644"), tree(true, "a.go", "100644"))
		},
		"a changed file the head tree does not name": func(s *server) {
			changeOf(s, 1, one, tree(false), tree(false, "a.go", "100644"))
		},
		"a changed file the base tree does not name": func(s *server) {
			changeOf(s, 1, one, tree(false, "a.go", "100644"), tree(false))
		},
		"a removed file the base tree does not name": func(s *server) {
			changeOf(s, 1, []map[string]any{{"filename": "a.go", "status": "removed", "deletions": 1}}, tree(false), tree(false))
		},
		"a renamed file without its old name": func(s *server) {
			changeOf(s, 1, []map[string]any{{"filename": "b.go", "status": "renamed"}}, tree(false, "b.go", "100644"), tree(false, "a.go", "100644"))
		},
		"no merge base": func(s *server) {
			changeOf(s, 1, one, tree(false, "a.go", "100644"), tree(false, "a.go", "100644"))
			s.on("GET /repos/o/r/compare/main...h1", jsonReply(map[string]any{}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := newServer(t)
			serve(s)
			got, err := c.ChangeRequestFiles(ctx, "o", "r", 5)
			if !errors.Is(err, forge.ErrIncomplete) || got != nil {
				t.Fatalf("ChangeRequestFiles = %+v, %v; want ErrIncomplete and no list", got, err)
			}
		})
	}
}

func TestChangeRequestFilesOfAMissingPullRequest(t *testing.T) {
	_, c := newServer(t)
	if _, err := c.ChangeRequestFiles(ctx, "o", "r", 5); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestBranchFileReadsTheFileOfTheBranch(t *testing.T) {
	s, c := newServer(t)
	body := `{"notes":["a"]}`
	// GitHub breaks the base64 into lines.
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	enc = enc[:8] + "\n" + enc[8:] + "\n"
	s.on("GET /repos/o/r/contents/.claude/merge-rules.json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ref") != "release/1" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		jsonReply(map[string]any{"type": "file", "encoding": "base64", "content": enc})(w, r)
	})
	got, found, err := c.BranchFile(ctx, "o", "r", "release/1", ".claude/merge-rules.json")
	if err != nil || !found || string(got) != body {
		t.Fatalf("BranchFile = %q, %v, %v", got, found, err)
	}
}

func TestBranchFileOfAMissingFile(t *testing.T) {
	_, c := newServer(t)
	got, found, err := c.BranchFile(ctx, "o", "r", "main", ".claude/merge-rules.json")
	if err != nil || found || got != nil {
		t.Fatalf("BranchFile = %q, %v, %v; want no file and no error", got, found, err)
	}
}

// A path that is no file on the branch, or a file GitHub does not hand over whole, is an error: it is not read as
// a missing file.
func TestBranchFileRefusesWhatIsNoWholeFile(t *testing.T) {
	for name, reply := range map[string]any{
		"a directory":                           []map[string]any{{"type": "file", "name": "x"}},
		"a submodule":                           map[string]any{"type": "submodule"},
		"a symbolic link":                       map[string]any{"type": "symlink", "target": "/etc/passwd"},
		"a file too large for the contents API": map[string]any{"type": "file", "encoding": "none", "content": ""},
		"broken base64":                         map[string]any{"type": "file", "encoding": "base64", "content": "@@"},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := newServer(t)
			s.on("GET /repos/o/r/contents/.claude/merge-rules.json", jsonReply(reply))
			got, found, err := c.BranchFile(ctx, "o", "r", "main", ".claude/merge-rules.json")
			if err == nil || found || got != nil {
				t.Fatalf("BranchFile = %q, %v, %v; want an error", got, found, err)
			}
			if strings.Contains(err.Error(), "passwd") {
				t.Errorf("the error repeats the answer: %v", err)
			}
		})
	}
}

// The base a change request targets comes with its state: the gate holds one that targets another branch.
func TestChangeRequestHeadNamesTheBase(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/pulls/5", jsonReply(map[string]any{"state": "open", "head": map[string]any{"sha": "h1"}, "base": map[string]any{"ref": "release/1"}}))
	st, err := c.ChangeRequestHead(ctx, "o", "r", 5)
	if err != nil || st.Base != "release/1" {
		t.Fatalf("ChangeRequestHead = %+v, %v; want the base release/1", st, err)
	}
}

// GitHub lists at most 3000 files of a pull request: a larger one is no list, and its files are not asked for.
func TestChangeRequestFilesOfMoreFilesThanGitHubLists(t *testing.T) {
	s, c := newServer(t)
	asked := false
	changeOf(s, 3001, nil, tree(false), tree(false))
	s.on("GET /repos/o/r/pulls/5/files", func(w http.ResponseWriter, r *http.Request) {
		asked = true
		jsonReply([]map[string]any{})(w, r)
	})
	if _, err := c.ChangeRequestFiles(ctx, "o", "r", 5); !errors.Is(err, forge.ErrIncomplete) {
		t.Fatalf("err = %v, want ErrIncomplete", err)
	}
	if asked {
		t.Fatal("the files of a pull request too large to list were asked for")
	}
}
