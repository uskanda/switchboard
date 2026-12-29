package gate

import (
	"testing"

	"github.com/uskanda/switchboard/internal/forge"
)

func TestTheFloorOfThePaths(t *testing.T) {
	extra := []string{"deploy/", "infra/prod.tf", "Secrets"}
	for _, tc := range []struct {
		file forge.ChangedFile
		want bool
	}{
		// What tells the agent what to do, and what guards it, at any depth.
		{forge.ChangedFile{Path: ".claude/settings.json"}, true},
		{forge.ChangedFile{Path: "web/.claude/skills/x/SKILL.md"}, true},
		{forge.ChangedFile{Path: ".claude"}, true},
		{forge.ChangedFile{Path: ".claude-plugin/plugin.json"}, true},
		{forge.ChangedFile{Path: "CLAUDE.md"}, true},
		{forge.ChangedFile{Path: "docs/CLAUDE.md"}, true},
		{forge.ChangedFile{Path: "CLAUDE.local.md"}, true},
		{forge.ChangedFile{Path: "a/b/AGENTS.md"}, true},
		{forge.ChangedFile{Path: ".mcp.json"}, true},
		{forge.ChangedFile{Path: "tools/.mcp.json"}, true},
		{forge.ChangedFile{Path: "CODEOWNERS"}, true},
		{forge.ChangedFile{Path: "docs/CODEOWNERS"}, true},
		{forge.ChangedFile{Path: ".gitattributes"}, true},
		{forge.ChangedFile{Path: "vendor/.gitattributes"}, true},
		// What sits at the root.
		{forge.ChangedFile{Path: ".github/workflows/ci.yml"}, true},
		{forge.ChangedFile{Path: ".github/dependabot.yml"}, true},
		{forge.ChangedFile{Path: ".gitlab/issue_templates/bug.md"}, true},
		{forge.ChangedFile{Path: ".gitlab-ci.yml"}, true},
		{forge.ChangedFile{Path: ".gitmodules"}, true},
		{forge.ChangedFile{Path: "docs/.github/workflows/ci.yml"}, false},
		{forge.ChangedFile{Path: "ci/.gitlab-ci.yml"}, false},
		{forge.ChangedFile{Path: "sub/.gitmodules"}, false},
		// The case is not told apart: a file system that folds it reads these as the names above.
		{forge.ChangedFile{Path: ".Claude/settings.json"}, true},
		{forge.ChangedFile{Path: "claude.MD"}, true},
		{forge.ChangedFile{Path: "docs/Agents.md"}, true},
		{forge.ChangedFile{Path: "AGENTſ.md"}, true},
		{forge.ChangedFile{Path: ".GitHub/workflows/ci.yml"}, true},
		{forge.ChangedFile{Path: ".GITLAB-CI.YML"}, true},
		// A renamed file is checked under both names.
		{forge.ChangedFile{Path: "docs/guide.md", Previous: "AGENTS.md"}, true},
		{forge.ChangedFile{Path: ".github/workflows/x.yml", Previous: "x.yml"}, true},
		{forge.ChangedFile{Path: "docs/b.md", Previous: "docs/a.md"}, false},
		// The project's own protected paths: a directory, a file, and a name without a slash, which is both.
		{forge.ChangedFile{Path: "deploy/prod.yaml"}, true},
		{forge.ChangedFile{Path: "Deploy/prod.yaml"}, true},
		{forge.ChangedFile{Path: "infra/prod.tf"}, true},
		{forge.ChangedFile{Path: "infra/prod.tf.bak"}, false},
		{forge.ChangedFile{Path: "secrets"}, true},
		{forge.ChangedFile{Path: "secrets/key.pem"}, true},
		{forge.ChangedFile{Path: "secrets2/key.pem"}, false},
		{forge.ChangedFile{Path: "src/deploy/prod.yaml"}, false},
		// A symbolic link or a submodule, before the change or after it.
		{forge.ChangedFile{Path: "docs/link", Special: true}, true},
		// A name with a control character reads as another text where it is shown.
		{forge.ChangedFile{Path: "docs/a\nb.md"}, true},
		{forge.ChangedFile{Path: "docs/a\tb.md"}, true},
		{forge.ChangedFile{Path: "docs/a\x7fb.md"}, true},
		{forge.ChangedFile{Path: "docs/b.md", Previous: "docs/a\x1bb.md"}, true},
		// Ordinary files.
		{forge.ChangedFile{Path: "src/a.go"}, false},
		{forge.ChangedFile{Path: "docs/claude.md.txt"}, false},
		{forge.ChangedFile{Path: "my.claude/x"}, false},
		{forge.ChangedFile{Path: "github/workflows/ci.yml"}, false},
		{forge.ChangedFile{Path: "文書/手引き.md"}, false},
	} {
		if got := touchesFloor([]forge.ChangedFile{{Path: "src/ok.go"}, tc.file}, extra); got != tc.want {
			t.Errorf("touchesFloor(%+v) = %v, want %v", tc.file, got, tc.want)
		}
	}
	if touchesFloor(nil, extra) {
		t.Error("a change of no file touches the floor")
	}
}
