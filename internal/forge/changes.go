package forge

import (
	"context"
	"errors"
)

// ErrIncomplete reports that the forge did not give the whole of what was asked for: a list it cut short, a diff it
// left out as too large, or a file whose mode it did not say. Whoever decides on the answer must not take the part
// for the whole.
var ErrIncomplete = errors.New("incomplete")

// ChangedFile is one file a change request changes.
type ChangedFile struct {
	// Path is where the file is after the change; for a removed file, where it was.
	Path string
	// Previous is where a renamed file was before the change, else "".
	Previous string
	// Added and Removed are the lines the change adds to the file and takes from it; 0 for a file the forge shows no
	// lines of, such as a binary one.
	Added, Removed int
	// Special is true when the file is not a regular file before the change or after it: a symbolic link, a
	// submodule, or anything else git has a mode for.
	Special bool
}

// ChangeSet is what a change request would bring into its base.
type ChangeSet struct {
	// Base is the branch the change request targets; Head the commit of its head the files were read at.
	Base, Head string
	// Files are the files it changes, each once.
	Files []ChangedFile
}

// Changes reads what a change request changes, and a file as a branch holds it, for the merge gate (ADR-089). It is
// kept apart from Forge: only the inbox service reads them, with the inbox token. Both need what a merge needs and
// no more: Contents and Pull requests on GitHub, the api scope on GitLab.
type Changes interface {
	// ChangeRequestFiles returns the base branch of the change request number and every file it changes. It returns
	// an error that matches ErrIncomplete when the forge gives only part of the list, leaves a diff out, or does not
	// say the mode of a file: no list is returned then.
	ChangeRequestFiles(ctx context.Context, owner, repo string, number int) (*ChangeSet, error)
	// BranchFile returns the content of the file path (from the repository's root) at the head of branch, and whether
	// the branch has that file. A path that is no file there (a directory, a submodule) is an error.
	BranchFile(ctx context.Context, owner, repo, branch, path string) (data []byte, found bool, err error)
}

// RegularMode reports whether the git mode of a tree entry is that of a regular file.
func RegularMode(mode string) bool { return mode == "100644" || mode == "100755" }
