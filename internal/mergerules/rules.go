// Package mergerules reads a project's rules for the merge gate: the file .claude/merge-rules.json on the project's
// base branch (ADR-089). Both sides of the gate read it: the agent hands its notes to the review run, and the inbox
// service judges a change request by the rest.
package mergerules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Path is where the rules are, from the repository's root. Only the copy on the base branch counts: a change request
// never sets the rules it is judged by.
const Path = ".claude/merge-rules.json"

// Rules are a project's rules. Every key may be left out.
type Rules struct {
	// HumanPaths are the paths whose changes a person merges; FreePaths those the project counts as not critical.
	HumanPaths []string `json:"human_paths"`
	FreePaths  []string `json:"free_paths"`
	// MaxLines and MaxFiles cap the size of a change the gate merges; nil sets no cap.
	MaxLines *int `json:"max_lines"`
	MaxFiles *int `json:"max_files"`
	// Notes tell the review run, in the owner's words, what the project counts as critical.
	Notes []string `json:"notes"`
}

// Parse reads the rules from the content of the file. A file that is not one JSON object, holds a key Rules does not
// have, or a value of another type or below zero is an error: such rules are used by nobody.
func Parse(data []byte) (*Rules, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var r *Rules
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w", Path, err)
	}
	if r == nil {
		return nil, fmt.Errorf("%s: not an object", Path)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: more than one JSON value", Path)
	}
	for name, n := range map[string]*int{"max_lines": r.MaxLines, "max_files": r.MaxFiles} {
		if n != nil && *n < 0 {
			return nil, fmt.Errorf("%s: %s is below 0", Path, name)
		}
	}
	for _, paths := range [][]string{r.HumanPaths, r.FreePaths} {
		if _, err := Globs(paths, false); err != nil {
			return nil, err
		}
	}
	return r, nil
}
