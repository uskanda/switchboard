package fake

import (
	"context"
	"fmt"

	"github.com/uskanda/switchboard/internal/forge"
)

var _ forge.Changes = (*Forge)(nil)

// SetChangeFiles records what change request number of owner/repo changes: its base branch, the head the files
// were read at, and the files.
func (f *Forge) SetChangeFiles(owner, repo string, number int, set forge.ChangeSet) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string]*forge.ChangeSet{}
	}
	f.files[changeKey(owner, repo, number)] = &set
}

// SetBranchFile sets the content of the file path on branch of owner/repo; nil removes the file.
func (f *Forge) SetBranchFile(owner, repo, branch, path string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.branchFiles == nil {
		f.branchFiles = map[string][]byte{}
	}
	key := owner + "/" + repo + ":" + branch + ":" + path
	if data == nil {
		delete(f.branchFiles, key)
		return
	}
	f.branchFiles[key] = data
}

// FileCalls is how many times ChangeRequestFiles was called; BranchFileCalls how many times BranchFile was.
func (f *Forge) FileCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fileCalls
}

func (f *Forge) BranchFileCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.branchFileCalls
}

// ChangeRequestFiles implements forge.Changes. A change request without files set is not found.
func (f *Forge) ChangeRequestFiles(_ context.Context, owner, repo string, number int) (*forge.ChangeSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fileCalls++
	if f.FailChanges != nil {
		return nil, f.FailChanges
	}
	set, ok := f.files[changeKey(owner, repo, number)]
	if !ok {
		return nil, fmt.Errorf("fake: files of change request %s/%s#%d: %w", owner, repo, number, forge.ErrNotFound)
	}
	out := *set
	out.Files = append([]forge.ChangedFile(nil), set.Files...)
	return &out, nil
}

// BranchFile implements forge.Changes.
func (f *Forge) BranchFile(_ context.Context, owner, repo, branch, path string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branchFileCalls++
	if f.FailBranchFile != nil {
		return nil, false, f.FailBranchFile
	}
	data, ok := f.branchFiles[owner+"/"+repo+":"+branch+":"+path]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), data...), true, nil
}
