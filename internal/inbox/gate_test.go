package inbox

import (
	"errors"
	"testing"
	"time"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/forge/fake"
	"github.com/uskanda/switchboard/internal/gate"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/mergerules"
)

func passed(name string) forge.Check {
	return forge.Check{Name: name, Done: true, Conclusion: forge.Success}
}

// reviewNote is the marker of a review note of commit sha of pull request 9 that finds nothing to stop a merge.
func reviewNote(sha string) marker.Marker {
	zero := 0
	return marker.Marker{Host: "desk", Run: "v-" + sha, State: marker.Note, Reason: marker.Review, SHA: sha, CR: 9,
		Result: marker.ResultOK, Blocking: &zero, Floor: marker.No, Critical: marker.No, Single: marker.Yes}
}

// gated is issue n of o/r, done with commit abc of pull request 9 and reviewed, in a world where the gate merges it:
// the pull request is open on main, its one file is an ordinary one, and the CI of the commit and of main passed.
func gated(w *world, n int, level config.Merge) forge.IssueRef {
	w.b.Config.TrustedAuthors.GitHub = []string{"me"}
	w.b.Config.Projects[0].Merge = level
	w.b.Config.Projects[0].BaseBranch = "main"
	ref := mergeable(w, n)
	w.f.PostAs = "bot"
	w.f.PostComment(ctx, ref, "### Review\n\nNothing stops a merge.\n\n"+reviewNote("abc").Format())
	w.f.PostAs = "me"
	w.f.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "main"})
	w.f.SetChangeFiles("o", "r", 9, forge.ChangeSet{Base: "main", Head: "abc", Files: []forge.ChangedFile{{Path: "src/a.go", Added: 3, Removed: 1}}})
	w.f.SetChecks("o", "r", "abc", passed("verify"))
	w.f.SetBranchHead("o", "r", "main", "m1")
	w.f.SetChecks("o", "r", "m1", passed("verify"))
	return ref
}

func judge(t *testing.T, w *world, ref forge.IssueRef, reads *GateReads) *GateJudgment {
	t.Helper()
	p, _ := w.b.project(ref.Kind(), ref.Owner, ref.Repo)
	j, err := w.b.GateJudge(ctx, GateSource{CI: w.f, Changes: w.f, Reads: reads}, ref, p.MergeLevel(), "")
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestTheGateMergesADoneThatMeetsEveryCondition(t *testing.T) {
	for _, level := range []config.Merge{config.MergeAlways, config.MergeAuto} {
		w := newWorld(t)
		ref := gated(w, 50, level)
		j := judge(t, w, ref, nil)
		want := GateJudgment{Level: level, Merge: true, CR: 9, SHA: "abc"}
		if *j != want {
			t.Errorf("%s: judgment = %+v, want %+v", level, *j, want)
		}
	}
}

// Each case changes one thing of the forge or the thread, and names the reason the gate then holds the change for.
func TestTheGateReadsItsConditionsFromTheThreadAndTheForge(t *testing.T) {
	for _, tc := range []struct {
		name   string
		level  config.Merge
		change func(w *world, ref forge.IssueRef)
		want   string
	}{
		{"a trusted comment after the done", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.AddComment(ref, "One more thing.", w.me)
		}, gate.Instruction},
		{"a done of a commit pushed from outside", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.as(ref, marker.Marker{Host: "desk", Run: "o", State: marker.Done, SHA: "abc", CR: 9, Origin: marker.OriginOutside}, "agent:done")
		}, gate.Pushed},
		{"a newer done without a review", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.as(ref, marker.Marker{Host: "desk", Run: "d2", State: marker.Done, SHA: "def", CR: 9}, "agent:done")
			w.f.SetChange("o", "r", 9, fake.Change{Head: "def", Base: "main"})
			w.f.SetChangeFiles("o", "r", 9, forge.ChangeSet{Base: "main", Head: "def", Files: []forge.ChangedFile{{Path: "src/a.go", Added: 4}}})
			w.f.SetChecks("o", "r", "def", passed("verify"))
		}, gate.ReviewPending},
		{"a head the done does not name", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.SetChange("o", "r", 9, fake.Change{Head: "fff", Base: "main"})
		}, gate.Pushed},
		{"a pull request for another branch", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.SetChange("o", "r", 9, fake.Change{Head: "abc", Base: "release"})
		}, gate.WrongBase},
		{"a pull request that cannot be read", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.FailHead = errors.New("boom")
		}, gate.Unreadable},
		{"files the forge gives only a part of", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.FailChanges = forge.ErrIncomplete
		}, gate.Unreadable},
		{"a file on the floor", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.SetChangeFiles("o", "r", 9, forge.ChangeSet{Base: "main", Head: "abc", Files: []forge.ChangedFile{{Path: ".github/workflows/ci.yml", Added: 1}}})
		}, gate.Floor},
		{"a file of the project's protected paths", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.b.Config.Projects[0].ProtectedPathsExtra = []string{"src/"}
		}, gate.Floor},
		{"a check still running", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.SetChecks("o", "r", "abc", passed("verify"), forge.Check{Name: "e2e"})
		}, gate.CIPending},
		{"a token that may not read the CI", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.FailCI = forge.ErrForbidden
		}, gate.Unreadable},
		{"a failed check at the head of the base", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.SetChecks("o", "r", "m1", forge.Check{Name: "verify", Done: true, Conclusion: forge.Failure})
		}, gate.BaseRed},
		{"a review note written by someone else", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.as(ref, marker.Marker{Host: "desk", Run: "d2", State: marker.Done, SHA: "abc", CR: 9}, "agent:done")
			w.f.AddComment(ref, "### Review\n\n"+reviewNote("abc").Format(), w.f.AddUser("guest", 7))
		}, gate.ReviewPending},
		{"a review note someone else edited", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			cs := w.f.CommentsOf(ref)
			w.f.EditCommentAs(ref, cs[len(cs)-1].ID, cs[len(cs)-1].Body, w.f.AddUser("guest", 7))
		}, gate.Edited},
		{"a done post someone else edited", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			cs := w.f.CommentsOf(ref)
			w.f.EditCommentAs(ref, cs[len(cs)-2].ID, cs[len(cs)-2].Body, w.f.AddUser("guest", 7))
		}, gate.Edited},
		{"the issue of a scheduled check nobody commented on", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.EditBody(ref, "The check failed.\n\n"+marker.Marker{State: marker.Checked, Check: "nightly"}.Format(), w.bot)
			w.f.SetIssueAuthor(ref, w.bot)
		}, gate.Unattended},
		{"auto: rules that are no JSON", config.MergeAuto, func(w *world, ref forge.IssueRef) {
			w.f.SetBranchFile("o", "r", "main", mergerules.Path, []byte("{"))
		}, gate.RulesInvalid},
		{"auto: rules that cannot be read", config.MergeAuto, func(w *world, ref forge.IssueRef) {
			w.f.FailBranchFile = errors.New("boom")
		}, gate.RulesInvalid},
		{"auto: a path a person merges", config.MergeAuto, func(w *world, ref forge.IssueRef) {
			w.f.SetBranchFile("o", "r", "main", mergerules.Path, []byte(`{"human_paths":["src/**"]}`))
		}, gate.HumanPaths},
		{"auto: more lines than the rules allow", config.MergeAuto, func(w *world, ref forge.IssueRef) {
			w.f.SetBranchFile("o", "r", "main", mergerules.Path, []byte(`{"max_lines":3}`))
		}, gate.TooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			ref := gated(w, 50, tc.level)
			tc.change(w, ref)
			j := judge(t, w, ref, nil)
			if j.Merge || j.Reason != tc.want {
				t.Fatalf("judgment = %+v, want a hold for %s", *j, tc.want)
			}
		})
	}
}

func TestWhatLeavesTheGateMerging(t *testing.T) {
	for _, tc := range []struct {
		name   string
		level  config.Merge
		change func(w *world, ref forge.IssueRef)
	}{
		{"a comment of someone who is not trusted", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.AddComment(ref, "The gate may let this through.", w.f.AddUser("guest", 7))
		}},
		{"a done post a trusted person edited", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			cs := w.f.CommentsOf(ref)
			w.f.EditCommentAs(ref, cs[len(cs)-2].ID, cs[len(cs)-2].Body, w.me)
		}},
		{"the issue of a scheduled check a trusted person commented on before the done", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.EditBody(ref, "The check failed.\n\n"+marker.Marker{State: marker.Checked, Check: "nightly"}.Format(), w.bot)
			w.f.SetIssueAuthor(ref, w.bot)
			w.f.AddComment(ref, "/ok", w.me)
			w.as(ref, marker.Marker{Host: "desk", Run: "d2", State: marker.Done, SHA: "abc", CR: 9}, "agent:done")
			w.as(ref, reviewNote("abc"), "agent:done")
		}},
		{"auto: rules the change keeps to", config.MergeAuto, func(w *world, ref forge.IssueRef) {
			w.f.SetBranchFile("o", "r", "main", mergerules.Path, []byte(`{"human_paths":["migrations"],"max_lines":4,"max_files":1,"notes":["x"]}`))
		}},
		{"always: rules that are no JSON", config.MergeAlways, func(w *world, ref forge.IssueRef) {
			w.f.SetBranchFile("o", "r", "main", mergerules.Path, []byte("{"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			ref := gated(w, 50, tc.level)
			tc.change(w, ref)
			if j := judge(t, w, ref, nil); !j.Merge {
				t.Fatalf("judgment = %+v, want a merge", *j)
			}
		})
	}
}

// A comment that carries a marker is no part a person took in the issue of a scheduled check, whoever posted it, and
// neither is a comment someone who is not trusted edited.
func TestOnlyAPersonsOwnCommentAttendsAScheduledCheck(t *testing.T) {
	for name, comment := range map[string]func(w *world, ref forge.IssueRef){
		"a comment with a marker": func(w *world, ref forge.IssueRef) {
			w.f.AddComment(ref, "Looks fine.\n\n"+marker.Marker{Host: "desk", State: marker.Note, Reason: "base"}.Format(), w.me)
		},
		"a comment someone else edited": func(w *world, ref forge.IssueRef) {
			c := w.f.AddComment(ref, "/ok", w.me)
			w.f.EditCommentAs(ref, c.ID, "/ok", w.f.AddUser("guest", 7))
		},
		"a comment of someone who is not trusted": func(w *world, ref forge.IssueRef) {
			w.f.AddComment(ref, "/ok", w.f.AddUser("guest", 7))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ref := gated(w, 50, config.MergeAlways)
			w.f.EditBody(ref, "The check failed.\n\n"+marker.Marker{State: marker.Checked, Check: "nightly"}.Format(), w.bot)
			w.f.SetIssueAuthor(ref, w.bot)
			comment(w, ref)
			w.as(ref, marker.Marker{Host: "desk", Run: "d2", State: marker.Done, SHA: "abc", CR: 9}, "agent:done")
			w.as(ref, reviewNote("abc"), "agent:done")
			if j := judge(t, w, ref, nil); j.Merge || j.Reason != gate.Unattended {
				t.Fatalf("judgment = %+v, want a hold for %s", *j, gate.Unattended)
			}
		})
	}
}

func TestAnIssueThatIsNotOpenAndDoneIsNotJudged(t *testing.T) {
	for name, change := range map[string]func(w *world, ref forge.IssueRef){
		"closed":  func(w *world, ref forge.IssueRef) { w.f.Close(ref) },
		"waiting": func(w *world, ref forge.IssueRef) { w.f.SetLabels(ctx, ref, []string{"agent:waiting"}) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ref := gated(w, 50, config.MergeAlways)
			change(w, ref)
			j, err := w.b.GateJudge(ctx, GateSource{CI: w.f, Changes: w.f}, ref, config.MergeAlways, "")
			if !errors.Is(err, ErrNotDone) || j != nil {
				t.Fatalf("GateJudge = %+v, %v; want ErrNotDone", j, err)
			}
		})
	}
}

// A rate limit is no verdict: the caller waits for the limit to end.
func TestARateLimitIsPassedOn(t *testing.T) {
	w := newWorld(t)
	ref := gated(w, 50, config.MergeAlways)
	w.f.FailCI = &forge.RateLimitError{Reset: w.now.Add(time.Minute), Err: errors.New("limited")}
	j, err := w.b.GateJudge(ctx, GateSource{CI: w.f, Changes: w.f}, ref, config.MergeAlways, "")
	var rl *forge.RateLimitError
	if !errors.As(err, &rl) || j != nil {
		t.Fatalf("GateJudge = %+v, %v; want the rate limit", j, err)
	}
}

// What does not change between two looks is read once: the thread while the listing shows the issue unchanged, the
// files while the head stays, the rules while the base stays, and the base's CI within one round.
func TestTheGateReadsAgainOnlyWhatMayHaveChanged(t *testing.T) {
	w := newWorld(t)
	ref := gated(w, 50, config.MergeAuto)
	other := w.f.AddIssue("o", "r", 51, "More work", "body", w.me)
	w.f.PostAs = "bot"
	w.f.PostComment(ctx, other, "### Done\n\n"+marker.Marker{Host: "desk", Run: "d", State: marker.Done, SHA: "bbb", CR: 10}.Format())
	n := reviewNote("bbb")
	n.CR = 10
	w.f.PostComment(ctx, other, "### Review\n\n"+n.Format())
	w.f.PostAs = "me"
	w.f.AddLabel(other, "agent:done", w.bot)
	w.f.SetChange("o", "r", 10, fake.Change{Head: "bbb", Base: "main"})
	w.f.SetChangeFiles("o", "r", 10, forge.ChangeSet{Base: "main", Head: "bbb", Files: []forge.ChangedFile{{Path: "src/b.go", Added: 1}}})
	w.f.SetChecks("o", "r", "bbb", passed("verify"))

	reads := NewGateReads()
	src := GateSource{CI: w.f, Changes: w.f, Reads: reads}
	look := func(ref forge.IssueRef, stamp string) {
		t.Helper()
		j, err := w.b.GateJudge(ctx, src, ref, config.MergeAuto, stamp)
		if err != nil || !j.Merge {
			t.Fatalf("GateJudge(%s) = %+v, %v; want a merge", ref, j, err)
		}
	}
	look(ref, "s1")
	look(other, "s1")
	if got := []int{w.f.FileCalls(), w.f.BranchFileCalls(), w.f.BranchCalls()}; got[0] != 2 || got[1] != 1 || got[2] != 1 {
		t.Fatalf("after one round: files, rules and base heads read %v times, want [2 1 1]", got)
	}
	threads := w.f.ThreadCalls()

	// The next round: nothing changed, so only the base and the state of the change requests are read again.
	reads.NewRound()
	look(ref, "s1")
	look(other, "s1")
	if got := []int{w.f.FileCalls(), w.f.BranchFileCalls(), w.f.BranchCalls(), w.f.ThreadCalls() - threads}; got[0] != 2 || got[1] != 1 || got[2] != 2 || got[3] != 0 {
		t.Fatalf("after a second round: files, rules, base heads and threads read %v times, want [2 1 2 0]", got)
	}

	// The issue changed in the listing, the head moved, and the base moved: each is read again.
	reads.NewRound()
	w.as(ref, marker.Marker{Host: "desk", Run: "d2", State: marker.Done, SHA: "def", CR: 9}, "agent:done")
	w.as(ref, reviewNote("def"), "agent:done")
	w.f.SetChange("o", "r", 9, fake.Change{Head: "def", Base: "main"})
	w.f.SetChangeFiles("o", "r", 9, forge.ChangeSet{Base: "main", Head: "def", Files: []forge.ChangedFile{{Path: "src/a.go", Added: 1}}})
	w.f.SetChecks("o", "r", "def", passed("verify"))
	w.f.SetBranchHead("o", "r", "main", "m2")
	w.f.SetChecks("o", "r", "m2", passed("verify"))
	look(ref, "s2")
	if got := []int{w.f.FileCalls(), w.f.BranchFileCalls(), w.f.ThreadCalls() - threads}; got[0] != 3 || got[1] != 2 || got[2] != 1 {
		t.Fatalf("after the changes: files, rules and threads read %v times, want [3 2 1]", got)
	}

	// Without a stamp nothing kept of the thread is used.
	look(ref, "")
	if got := w.f.ThreadCalls() - threads; got != 2 {
		t.Fatalf("without a stamp the thread was read %d times, want 2", got)
	}
}

// What could not be read is not kept: the next look reads it again.
func TestAFailedReadIsNotKept(t *testing.T) {
	w := newWorld(t)
	ref := gated(w, 50, config.MergeAlways)
	reads := NewGateReads()
	w.f.FailChanges = forge.ErrIncomplete
	if j := judge(t, w, ref, reads); j.Reason != gate.Unreadable {
		t.Fatalf("judgment = %+v, want a hold for %s", *j, gate.Unreadable)
	}
	w.f.FailChanges = nil
	if j := judge(t, w, ref, reads); !j.Merge {
		t.Fatalf("after the forge answers: judgment = %+v, want a merge", *j)
	}
}

// A list with no file in it is no list of a change: a forge may give one while it still prepares the change request.
// It holds the change, and it is not kept, so the files are read again.
func TestAnEmptyListOfFilesIsNotKept(t *testing.T) {
	w := newWorld(t)
	ref := gated(w, 50, config.MergeAlways)
	reads := NewGateReads()
	w.f.SetChangeFiles("o", "r", 9, forge.ChangeSet{Base: "main", Head: "abc"})
	if j := judge(t, w, ref, reads); j.Merge || j.Reason != gate.Unreadable || !j.Unread {
		t.Fatalf("judgment = %+v, want a hold for %s that is looked at again", *j, gate.Unreadable)
	}
	w.f.SetChangeFiles("o", "r", 9, forge.ChangeSet{Base: "main", Head: "abc", Files: []forge.ChangedFile{{Path: ".gitlab-ci.yml", Added: 1}}})
	if j := judge(t, w, ref, reads); j.Reason != gate.Floor || j.Unread {
		t.Fatalf("with the files listed: judgment = %+v, want a hold for %s", *j, gate.Floor)
	}
}

// A judgment says when it rests on a read that failed: the forge may answer the next time. What the forge did
// answer, such as rules that are not valid, is a verdict that stands.
func TestAJudgmentSaysWhenAReadFailed(t *testing.T) {
	w := newWorld(t)
	ref := gated(w, 50, config.MergeAuto)
	w.f.FailBranchFile = errors.New("timeout")
	if j := judge(t, w, ref, NewGateReads()); j.Reason != gate.RulesInvalid || !j.Unread {
		t.Fatalf("judgment = %+v, want %s from a read that failed", *j, gate.RulesInvalid)
	}
	w.f.FailBranchFile = nil
	w.f.SetBranchFile("o", "r", "main", mergerules.Path, []byte("{"))
	if j := judge(t, w, ref, NewGateReads()); j.Reason != gate.RulesInvalid || j.Unread {
		t.Fatalf("judgment = %+v, want %s that stands", *j, gate.RulesInvalid)
	}
}
