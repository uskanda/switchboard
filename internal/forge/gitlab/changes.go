package gitlab

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/uskanda/switchboard/internal/forge"
)

var _ forge.Changes = (*Client)(nil)

// noMode is the mode GitLab gives for the side of a diff the file does not exist on.
const noMode = "0"

// glDiff is one entry of the diffs of a merge request. The modes are pointers so that one GitLab left out is told
// from "0"; collapsed and too_large are, so that a GitLab that does not send them is told from one that says no.
type glDiff struct {
	OldPath   string  `json:"old_path"`
	NewPath   string  `json:"new_path"`
	AMode     *string `json:"a_mode"`
	BMode     *string `json:"b_mode"`
	Diff      string  `json:"diff"`
	Collapsed *bool   `json:"collapsed"`
	TooLarge  *bool   `json:"too_large"`
}

// leftOut reports whether GitLab left the diff of d out, or may have: a GitLab that says neither collapsed nor
// too_large gives an empty diff for a file it left out, as it does for a rename.
func (d glDiff) leftOut() bool {
	if d.Collapsed == nil || d.TooLarge == nil {
		return d.Diff == ""
	}
	return *d.Collapsed || *d.TooLarge
}

// ChangeRequestFiles implements forge.Changes (V70). Every entry of the diffs names the modes of its file, so no
// tree is read. GitLab gives no counts of lines: they are counted in the diff of each entry, which GitLab leaves out
// of a large one (too_large, collapsed). It lists a bounded number of files, and says so in changes_count ("1000+").
// Each of these is told from the answer, and is then no list.
func (c *Client) ChangeRequestFiles(ctx context.Context, owner, repo string, number int) (*forge.ChangeSet, error) {
	var mr struct {
		TargetBranch string          `json:"target_branch"`
		SHA          string          `json:"sha"`
		ChangesCount json.RawMessage `json:"changes_count"`
	}
	path := fmt.Sprintf("%s/merge_requests/%d", project(owner, repo), number)
	if _, err := c.do(ctx, http.MethodGet, c.url(path, nil), nil, &mr); err != nil {
		return nil, err
	}
	if mr.TargetBranch == "" || mr.SHA == "" {
		return nil, fmt.Errorf("gitlab: merge request !%d: no target branch or head in the answer: %w", number, forge.ErrIncomplete)
	}
	count, err := changesCount(mr.ChangesCount)
	if err != nil {
		return nil, fmt.Errorf("gitlab: merge request !%d: %w", number, err)
	}
	var diffs []glDiff
	if _, err := pages(ctx, c, c.url(path+"/diffs", url.Values{"per_page": {"100"}}), 0, func(p []glDiff) { diffs = append(diffs, p...) }); err != nil {
		return nil, err
	}
	if len(diffs) != count {
		return nil, fmt.Errorf("gitlab: merge request !%d: %d of its %d changes are listed: %w", number, len(diffs), count, forge.ErrIncomplete)
	}
	out := &forge.ChangeSet{Base: mr.TargetBranch, Head: mr.SHA}
	for _, d := range diffs {
		switch {
		case d.NewPath == "" || d.OldPath == "":
			return nil, fmt.Errorf("gitlab: merge request !%d: a change without its path: %w", number, forge.ErrIncomplete)
		case d.leftOut():
			return nil, fmt.Errorf("gitlab: merge request !%d: the diff of a file is left out: %w", number, forge.ErrIncomplete)
		case d.AMode == nil || d.BMode == nil || *d.AMode == "" || *d.BMode == "":
			return nil, fmt.Errorf("gitlab: merge request !%d: a change without its modes: %w", number, forge.ErrIncomplete)
		}
		cf := forge.ChangedFile{Path: d.NewPath}
		if d.OldPath != d.NewPath {
			cf.Previous = d.OldPath
		}
		cf.Added, cf.Removed = countLines(d.Diff)
		cf.Special = (*d.AMode != noMode && !forge.RegularMode(*d.AMode)) || (*d.BMode != noMode && !forge.RegularMode(*d.BMode))
		out.Files = append(out.Files, cf)
	}
	return out, nil
}

// changesCount reads changes_count of a merge request: a number as a string, or a number with "+" when GitLab lists
// only a part of the changes. Without a count GitLab has not made the diff of the merge request yet, or it has no
// changes: neither is a list.
func changesCount(raw json.RawMessage) (int, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, fmt.Errorf("GitLab has not counted its changes: %w", forge.ErrIncomplete)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		var n int
		if err := json.Unmarshal(raw, &n); err != nil || n < 0 {
			return 0, fmt.Errorf("its count of changes cannot be read: %w", forge.ErrIncomplete)
		}
		return n, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		// "1000+": more than GitLab lists.
		return 0, fmt.Errorf("it has more changes (%s) than GitLab lists: %w", s, forge.ErrIncomplete)
	}
	return n, nil
}

// countLines counts the lines a diff of one file adds and removes. The diff starts at its first hunk, with no file
// header, so every line that starts with + or - inside a hunk is a line of the file.
func countLines(diff string) (added, removed int) {
	inHunk := false
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case !inHunk:
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}

// fileNotFound is the message of GitLab's 404 for a file the branch does not have. A project or a branch the token
// does not see is a 404 too, with another message: neither is a missing file.
const fileNotFound = "404 File Not Found"

// BranchFile implements forge.Changes (V71).
func (c *Client) BranchFile(ctx context.Context, owner, repo, branch, path string) ([]byte, bool, error) {
	var f struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	u := c.url(project(owner, repo)+"/repository/files/"+url.PathEscape(path), url.Values{"ref": {branch}})
	if _, err := c.do(ctx, http.MethodGet, u, nil, &f); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusNotFound && ae.message == fileNotFound {
			return nil, false, nil
		}
		return nil, false, err
	}
	if f.Encoding != "base64" {
		return nil, false, fmt.Errorf("gitlab: %s on %s: the content comes as %q, not base64", path, branch, f.Encoding)
	}
	data, err := base64.StdEncoding.DecodeString(f.Content)
	if err != nil {
		return nil, false, fmt.Errorf("gitlab: %s on %s: decode the content: %w", path, branch, err)
	}
	return data, true, nil
}
