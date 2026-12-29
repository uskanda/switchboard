package inbox

import (
	"fmt"
	"strings"
	"time"

	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/gate"
	"github.com/uskanda/switchboard/internal/marker"
)

// gateNoteText is the wording of the record the merge gate leaves on a change request it merged.
type gateNoteText struct {
	title    string
	lead     func(change string) string
	pull     string
	merge    string
	level    string
	commit   string
	rules    string
	byRules  map[string]string
	size     string
	sizeOf   func(files, lines int) string
	review   string
	ci       string
	passed   func(n int) string
	verified string
}

var gateNoteTexts = map[string]gateNoteText{
	"en": {
		title: "Merged by the merge gate",
		lead: func(change string) string {
			return "Switchboard's merge gate merged this " + change + ". No person pressed merge: every condition of the gate held."
		},
		pull: "pull request", merge: "merge request",
		level: "Level", commit: "Commit", rules: "Rules", size: "Size", review: "Review", ci: "CI",
		byRules: map[string]string{
			gate.RulesNotAsked: "not read at this level",
			gate.RulesAbsent:   "the base branch has no rules file",
			gate.RulesWithin:   "within the project's rules",
			gate.RulesFree:     "every file is one of the rules' free paths",
		},
		sizeOf: func(files, lines int) string {
			return fmt.Sprintf("%d %s, %d %s", files, plural(files, "file"), lines, plural(lines, "line"))
		},
		passed: func(n int) string {
			if n == 1 {
				return "1 check passed"
			}
			return fmt.Sprintf("%d checks passed", n)
		},
		verified: "no check passed on the forge; the agent's verify command passed for this commit",
	},
	"ja": {
		title: "関門がマージした",
		lead: func(change string) string {
			return "Switchboardのマージの関門が、この" + change + "をマージした。人はマージを押していない。関門の条件は、全部そろっていた。"
		},
		pull: "プルリクエスト", merge: "マージリクエスト",
		level: "段階", commit: "コミット", rules: "ルール", size: "大きさ", review: "判定役", ci: "CI",
		byRules: map[string]string{
			gate.RulesNotAsked: "この段階では読まない",
			gate.RulesAbsent:   "統合先のブランチにルールのファイルが無い",
			gate.RulesWithin:   "プロジェクトのルールの範囲に収まっている",
			gate.RulesFree:     "どのファイルも、ルールの free_paths に当たる",
		},
		sizeOf:   func(files, lines int) string { return fmt.Sprintf("%dファイル、%d行", files, lines) },
		passed:   func(n int) string { return fmt.Sprintf("%d件のチェックが通った", n) },
		verified: "フォージで通ったチェックは無い。このコミットで、エージェントの検証のコマンドが通った",
	},
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// GateNote is the record the merge gate leaves on the change request of ref after it merged it at at: the level,
// the commit, how the project's rules bore on the change, its size, the values of the review's answer and the CI.
// It is written in the language of the comments and ends in a marker (state=gate reason=merged) that tells the gate
// wrote it. It holds fixed words, counts and the values of markers, and quotes nothing a run or a person wrote.
func (b *Inbox) GateNote(ref forge.IssueRef, j *GateJudgment, at time.Time) string {
	t, ok := gateNoteTexts[b.Config.Comments.Language]
	if !ok {
		t = gateNoteTexts["en"]
	}
	change := t.pull
	if ref.Kind() == forge.GitLab {
		change = t.merge
	}
	ci := t.passed(j.Basis.Passed)
	if j.Basis.Verified {
		ci = t.verified
	}
	var s strings.Builder
	fmt.Fprintf(&s, "### %s\n\n%s\n\n", t.title, t.lead(change))
	fmt.Fprintf(&s, "- %s: `%s`\n", t.level, j.Level)
	fmt.Fprintf(&s, "- %s: `%s`\n", t.commit, j.SHA)
	fmt.Fprintf(&s, "- %s: %s\n", t.rules, t.byRules[j.Basis.Rules])
	fmt.Fprintf(&s, "- %s: %s\n", t.size, t.sizeOf(j.Basis.Files, j.Basis.Lines))
	fmt.Fprintf(&s, "- %s: `blocking=%d floor=%s critical=%s single=%s`\n", t.review, j.Review.Blocking, j.Review.Floor, j.Review.Critical, j.Review.Single)
	fmt.Fprintf(&s, "- %s: %s\n\n", t.ci, ci)
	s.WriteString(marker.Marker{Host: b.Config.Host.Name, State: marker.Gate, Reason: marker.Merged, SHA: j.SHA, CR: j.CR, At: at}.Format())
	return s.String()
}
