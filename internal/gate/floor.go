package gate

import (
	"strings"

	"github.com/uskanda/switchboard/internal/forge"
)

// The floor: the paths whose changes a person merges in every project, whatever its merge is (ADR-089).
var (
	// floorAnywhere are names that count at any depth: what tells the agent what to do and what guards it, which
	// Claude Code reads in every directory, and what changes who reviews a path and how a diff is shown.
	floorAnywhere = []string{".claude", ".claude-plugin", "CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", ".mcp.json", "CODEOWNERS", ".gitattributes"}
	// floorAtRoot are names that count at the repository's root: the definitions of the CI, the settings of the
	// forge, and the submodules.
	floorAtRoot = []string{".github", ".gitlab", ".gitlab-ci.yml", ".gitmodules"}
)

// touchesFloor reports whether a change of files touches the floor. extra are the project's protected_paths_extra:
// each is the file of that path and everything under a directory of that name.
func touchesFloor(files []forge.ChangedFile, extra []string) bool {
	for _, f := range files {
		if f.Special || onFloor(f.Path, extra) || (f.Previous != "" && onFloor(f.Previous, extra)) {
			return true
		}
	}
	return false
}

// onFloor reports whether path is on the floor. Names are compared without regard to case, as a file system that
// folds case reads them.
func onFloor(path string, extra []string) bool {
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return true // shown in a list or a record, such a name reads as another text
		}
	}
	elems := strings.Split(path, "/")
	if in(floorAtRoot, elems[0]) {
		return true
	}
	for _, e := range elems {
		if in(floorAnywhere, e) {
			return true
		}
	}
	for _, p := range extra {
		p = strings.Trim(strings.TrimSpace(p), "/")
		if p == "" {
			continue
		}
		if len(path) >= len(p) && strings.EqualFold(path[:len(p)], p) && (len(path) == len(p) || path[len(p)] == '/') {
			return true
		}
	}
	return false
}

func in(names []string, name string) bool {
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}
