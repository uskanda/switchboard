package agent

import (
	"strings"
	"testing"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/marker"
)

// alignDecl is the declaration of a plan run that asks n alignment questions.
func alignDecl(n int) string {
	var items []map[string]any
	for i := 0; i < n; i++ {
		items = append(items, declared("Name", "Which file name?", "The code uses .txt."))
	}
	return result(map[string]any{"status": "align", "title": "Add the greeting", "questions": items})
}

func TestAutoReadyAlignsThenImplementsWithoutTheApproval(t *testing.T) {
	x := newH(t, "", autoProject)
	x.step(1, alignDecl(2))
	x.step(2, implementDecl("## Assumptions\n- greeting.txt\n\n1. Add greeting.txt."))
	x.step(3, commit("greeting.txt", "hi")+done("Added greeting.txt."))
	x.startReady()
	p := x.lastPost(x.ref)
	if p.Marker.Reason != marker.PlanQuestions || !p.Marker.Align || p.Marker.Q != 2 || x.labels(x.ref) != "agent:waiting" {
		t.Fatalf("post = %+v labels=%q, want an alignment round of 2 questions", p.Marker, x.labels(x.ref))
	}
	for _, want := range []string{"A few points to settle", "without asking you to approve a plan", "**Q1**", "**Q2**"} {
		if !strings.Contains(p.Body, want) {
			t.Errorf("the alignment comment lacks %q:\n%s", want, p.Body)
		}
	}
	if !strings.Contains(x.file("argv-1"), `"align"`) {
		t.Error("the first plan run of an auto cycle was not offered the align status")
	}
	p = x.replyAndRun("/ok")
	if p.Marker.State != marker.Done || x.starts() != 3 {
		t.Fatalf("post = %+v starts = %d, want done right after the alignment", p.Marker, x.starts())
	}
	argv, sys := x.file("argv-2"), x.file("system-2.md")
	if !strings.Contains(argv, `"implement"`) || strings.Contains(argv, `"align"`) {
		t.Errorf("the plan run after the alignment got the wrong statuses:\n%s", argv)
	}
	if !strings.Contains(sys, "## After the alignment questions") {
		t.Errorf("the plan run after the alignment lacks its rules:\n%s", sys)
	}
	_, body, m := x.skipComment()
	if m.Mode != marker.ModeDirect || !strings.Contains(body, "Your answers settle the open points") || !strings.Contains(body, "greeting.txt") {
		t.Fatalf("skip comment (%+v):\n%s", m, body)
	}
}

func TestAnAnswerThatOpensDecisionsGoesBackToTheApproval(t *testing.T) {
	x := newH(t, "", autoProject)
	x.step(1, alignDecl(1))
	x.step(2, questions([3]string{"Scope", "Which scope?", "A."}))
	x.step(3, implementDecl("Skip after all."))
	x.startReady()
	x.replyAndRun("/ok q1 is B, and also add a farewell")
	if p := x.lastPost(x.ref); p.Marker.Reason != marker.PlanQuestions || p.Marker.Align || p.Marker.Q != 2 {
		t.Fatalf("post = %+v, want a full round numbered from 2", p.Marker)
	}
	p := x.replyAndRun("/ok")
	if strings.Contains(x.file("argv-3"), `"implement"`) {
		t.Error("a plan run after a full round was offered the skip")
	}
	if p.Marker.Reason != "error" || x.starts() != 3 {
		t.Fatalf("an implement after a full round: post = %+v starts = %d; want an error", p.Marker, x.starts())
	}
}

func TestAnAlignOfTooManyQuestionsIsAFullRound(t *testing.T) {
	x := newH(t, "", autoProject)
	x.step(1, alignDecl(maxAlign+1))
	x.startReady()
	p := x.lastPost(x.ref)
	if p.Marker.Reason != marker.PlanQuestions || p.Marker.Align || strings.Contains(p.Body, "A few points to settle") {
		t.Fatalf("post = %+v:\n%s", p.Marker, p.Body)
	}
}

func TestAlignIsRefusedOutsideAnAutoCycle(t *testing.T) {
	x := newH(t, "", func(c *config.Config) { c.Projects[0].PlanFirst = config.PlanAlways })
	x.step(1, alignDecl(1))
	x.startReady()
	if strings.Contains(x.file("argv-1"), `"align"`) {
		t.Error("the schema offers the align status")
	}
	if p := x.lastPost(x.ref); p.Marker.Reason != "error" {
		t.Fatalf("post = %+v, want an error", p.Marker)
	}
}

func TestTheAlignmentInJapanese(t *testing.T) {
	x := newH(t, "", func(c *config.Config) { autoProject(c); c.Comments.Language = "ja" })
	x.step(1, alignDecl(1))
	x.step(2, implementDecl("greeting.txtを足す。"))
	x.step(3, commit("greeting.txt", "hi")+done("足しました。"))
	x.startReady()
	if p := x.lastPost(x.ref); !strings.Contains(p.Body, "実装の前に確かめたい点") || !strings.Contains(p.Body, "計画の承認を待たずに実装します") {
		t.Fatalf("alignment comment:\n%s", p.Body)
	}
	x.replyAndRun("/ok")
	if _, body, _ := x.skipComment(); !strings.Contains(body, "返答で確かめたい点が決まったので") {
		t.Fatalf("skip comment:\n%s", body)
	}
}
