package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/uskanda/switchboard/internal/forge"
)

var _ forge.Changes = (*Client)(nil)

// escapePath escapes each element of a path or a ref for the path of a URL, keeping the slashes.
func escapePath(p string) string {
	elems := strings.Split(p, "/")
	for i, e := range elems {
		elems[i] = url.PathEscape(e)
	}
	return strings.Join(elems, "/")
}

// maxListedFiles is how many files of a pull request GitHub lists at most.
const maxListedFiles = 3000

// ChangeRequestFiles implements forge.Changes (V69). The list of files has no modes, so the modes come from two
// trees: that of the head, and that of the commit the pull request forked from its base at (the merge base, which the
// comparison names; base.sha of the pull request may be older). GitHub lists at most 3000 files and cuts a large
// tree short: both are told from the answer, and are then no list.
func (c *Client) ChangeRequestFiles(ctx context.Context, owner, repo string, number int) (*forge.ChangeSet, error) {
	var pr struct {
		ChangedFiles int `json:"changed_files"`
		Base         struct {
			Ref string `json:"ref"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number)
	if _, err := c.do(ctx, http.MethodGet, c.url(path, nil), nil, &pr, nil); err != nil {
		return nil, err
	}
	if pr.Base.Ref == "" || pr.Head.SHA == "" {
		return nil, fmt.Errorf("github: pull request #%d: no base or head in the answer: %w", number, forge.ErrIncomplete)
	}
	if pr.ChangedFiles > maxListedFiles {
		return nil, fmt.Errorf("github: pull request #%d: GitHub lists %d of its %d files: %w", number, maxListedFiles, pr.ChangedFiles, forge.ErrIncomplete)
	}
	type ghFile struct {
		Filename  string `json:"filename"`
		Previous  string `json:"previous_filename"`
		Status    string `json:"status"`
		Additions int    `json:"additions"`
		Deletions int    `json:"deletions"`
	}
	var files []ghFile
	if err := pages(ctx, c, c.url(path+"/files", url.Values{"per_page": {"100"}}), func(p []ghFile) { files = append(files, p...) }); err != nil {
		return nil, err
	}
	if len(files) != pr.ChangedFiles {
		return nil, fmt.Errorf("github: pull request #%d: %d of its %d files are listed: %w", number, len(files), pr.ChangedFiles, forge.ErrIncomplete)
	}
	var cmp struct {
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	// per_page bounds the commits of the answer, which are not read.
	compare := fmt.Sprintf("/repos/%s/%s/compare/%s...%s", owner, repo, escapePath(pr.Base.Ref), pr.Head.SHA)
	if _, err := c.do(ctx, http.MethodGet, c.url(compare, url.Values{"per_page": {"1"}}), nil, &cmp, nil); err != nil {
		return nil, err
	}
	if cmp.MergeBase.SHA == "" {
		return nil, fmt.Errorf("github: pull request #%d: no merge base with %s: %w", number, pr.Base.Ref, forge.ErrIncomplete)
	}
	after, err := c.modes(ctx, owner, repo, pr.Head.SHA)
	if err != nil {
		return nil, err
	}
	before, err := c.modes(ctx, owner, repo, cmp.MergeBase.SHA)
	if err != nil {
		return nil, err
	}
	out := &forge.ChangeSet{Base: pr.Base.Ref, Head: pr.Head.SHA}
	for _, f := range files {
		cf := forge.ChangedFile{Path: f.Filename, Added: f.Additions, Removed: f.Deletions}
		was := f.Filename
		if f.Status == "renamed" || f.Status == "copied" {
			if f.Previous == "" {
				return nil, fmt.Errorf("github: pull request #%d: a %s file without its old name: %w", number, f.Status, forge.ErrIncomplete)
			}
			cf.Previous, was = f.Previous, f.Previous
		}
		// A file is in the tree of every side it exists on; one whose mode is not there cannot be judged.
		am, inHead := after[f.Filename]
		bm, inBase := before[was]
		if (f.Status != "removed" && !inHead) || (f.Status != "added" && !inBase) {
			return nil, fmt.Errorf("github: pull request #%d: the mode of a %s file is in no tree: %w", number, f.Status, forge.ErrIncomplete)
		}
		cf.Special = (inHead && !forge.RegularMode(am)) || (inBase && !forge.RegularMode(bm))
		out.Files = append(out.Files, cf)
	}
	return out, nil
}

// modes reads the mode of every entry of the tree of commit sha, by path.
func (c *Client) modes(ctx context.Context, owner, repo, sha string) (map[string]string, error) {
	var t struct {
		Tree []struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	path := fmt.Sprintf("/repos/%s/%s/git/trees/%s", owner, repo, sha)
	if _, err := c.do(ctx, http.MethodGet, c.url(path, url.Values{"recursive": {"1"}}), nil, &t, nil); err != nil {
		return nil, err
	}
	if t.Truncated {
		return nil, fmt.Errorf("github: the tree of %s is cut short: %w", sha, forge.ErrIncomplete)
	}
	out := make(map[string]string, len(t.Tree))
	for _, e := range t.Tree {
		out[e.Path] = e.Mode
	}
	return out, nil
}

// BranchFile implements forge.Changes (V71). A missing file is a 404. A token that may merge may read contents, so
// a 404 is not a token without the permission: the gate, which reads its rules here, merges with the same token.
func (c *Client) BranchFile(ctx context.Context, owner, repo, branch, path string) ([]byte, bool, error) {
	var raw []byte
	u := c.url(fmt.Sprintf("/repos/%s/%s/contents/%s", owner, repo, escapePath(path)), url.Values{"ref": {branch}})
	if _, err := c.do(ctx, http.MethodGet, u, nil, &raw, nil); err != nil {
		if errors.Is(err, forge.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var f struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	// A directory is answered with a list.
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
		return nil, false, fmt.Errorf("github: %s on %s is a directory", path, branch)
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, false, fmt.Errorf("github: %s on %s: decode: %w", path, branch, err)
	}
	if f.Type != "file" || f.Encoding != "base64" {
		return nil, false, fmt.Errorf("github: %s on %s is no file GitHub hands over whole (type %q, encoding %q)", path, branch, f.Type, f.Encoding)
	}
	data, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(f.Content))
	if err != nil {
		return nil, false, fmt.Errorf("github: %s on %s: decode the content: %w", path, branch, err)
	}
	return data, true, nil
}
