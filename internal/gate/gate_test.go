package gate

import (
	"testing"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/mergerules"
)

func ok(name string) forge.Check {
	return forge.Check{Name: name, Done: true, Conclusion: forge.Success}
}

func review(sha string, cr, blocking int, floor, critical, single string) *marker.Marker {
	return &marker.Marker{State: marker.Note, Reason: marker.Review, SHA: sha, CR: cr, Result: marker.ResultOK,
		Blocking: &blocking, Floor: floor, Critical: critical, Single: single}
}

func files(fs ...forge.ChangedFile) *Files {
	return &Files{OK: true, Set: forge.ChangeSet{Base: "main", Head: "def", Files: fs}}
}

func rules(r mergerules.Rules) *Rules { return &Rules{State: RulesRead, Rules: &r} }

func intp(n int) *int { return &n }

// passing is a done change request that meets every condition of the level: commit def, change request 9, on main.
func passing(level config.Merge) Input {
	in := Input{
		Level:      level,
		BaseBranch: "main",
		Done:       &marker.Marker{State: marker.Done, SHA: "def", CR: 9},
		Review:     review("def", 9, 0, marker.No, marker.No, marker.Yes),
		Change:     &Change{OK: true, State: forge.ChangeRequestState{State: forge.CROpen, Head: "def", Base: "main"}},
		Files:      files(forge.ChangedFile{Path: "src/a.go", Added: 10, Removed: 2}),
		Checks:     &Checks{OK: true, List: []forge.Check{ok("verify")}},
		BaseChecks: &Checks{OK: true, List: []forge.Check{ok("verify")}},
	}
	if level == config.MergeAuto {
		in.Rules = &Rules{State: RulesNone}
	}
	return in
}

func TestAChangeThatMeetsEveryConditionIsMerged(t *testing.T) {
	for _, level := range []config.Merge{config.MergeAlways, config.MergeAuto} {
		if v := Judge(passing(level)); !v.Merge || v.Reason != "" || v.Need != NeedNothing {
			t.Errorf("%s: Judge = %+v, want a merge", level, v)
		}
	}
}

// Each case changes one thing of a passing change request, and names the reason the gate then holds it for.
func TestTheGateHoldsWithTheReasonOfTheConditionNotMet(t *testing.T) {
	type change func(in *Input)
	always, auto := config.MergeAlways, config.MergeAuto
	for _, tc := range []struct {
		name   string
		level  config.Merge
		change change
		want   string
	}{
		// The state of the done.
		{"no done post", always, func(in *Input) { in.Done = nil }, NoChangeRequest},
		{"a done without a change request", always, func(in *Input) { in.Done.CR = 0 }, NoChangeRequest},
		{"a done without a commit", always, func(in *Input) { in.Done.SHA = "" }, NoChangeRequest},
		{"a post of the agent someone else edited", always, func(in *Input) { in.Edited = true }, Edited},
		{"a trusted comment after the done", always, func(in *Input) { in.Instructed = true }, Instruction},
		{"a done of a commit pushed from outside", always, func(in *Input) { in.Done.Origin = marker.OriginOutside }, Pushed},
		{"a change request that cannot be read", always, func(in *Input) { in.Change = &Change{} }, Unreadable},
		{"a merged change request", always, func(in *Input) { in.Change.State.State = forge.CRMerged }, NotOpen},
		{"a closed change request", always, func(in *Input) { in.Change.State.State = forge.CRClosed }, NotOpen},
		{"a head that is not the done commit", always, func(in *Input) { in.Change.State.Head = "fff" }, Pushed},
		{"a change request for another branch", always, func(in *Input) { in.Change.State.Base = "release" }, WrongBase},
		{"a change request without its base", always, func(in *Input) { in.Change.State.Base = "" }, WrongBase},
		{"a conflict with the base", always, func(in *Input) { in.Change.State.Conflict = true }, Conflict},
		{"a forge still computing the merge", always, func(in *Input) { in.Change.State.Computing = true }, Computing},
		// The files.
		{"files that cannot be read", always, func(in *Input) { in.Files = &Files{} }, Unreadable},
		{"files read at another head", always, func(in *Input) { in.Files.Set.Head = "fff" }, Pushed},
		{"files read against another base", always, func(in *Input) { in.Files.Set.Base = "release" }, WrongBase},
		// The CI.
		{"checks that cannot be read", always, func(in *Input) { in.Checks = &Checks{} }, Unreadable},
		{"a check still running", always, func(in *Input) { in.Checks.List = append(in.Checks.List, forge.Check{Name: "e2e"}) }, CIPending},
		{"a failed check", always, func(in *Input) {
			in.Checks.List = append(in.Checks.List, forge.Check{Name: "e2e", Done: true, Conclusion: forge.Failure})
		}, CIFailed},
		{"a check that timed out", always, func(in *Input) {
			in.Checks.List = append(in.Checks.List, forge.Check{Name: "e2e", Done: true, Conclusion: forge.TimedOut})
		}, CIFailed},
		{"a cancelled check", always, func(in *Input) {
			in.Checks.List = append(in.Checks.List, forge.Check{Name: "e2e", Done: true, Conclusion: forge.Cancelled})
		}, CIFailed},
		{"a check with a conclusion the gate does not know", always, func(in *Input) {
			in.Checks.List = append(in.Checks.List, forge.Check{Name: "e2e", Done: true, Conclusion: "action_required"})
		}, CIFailed},
		{"a running check beside a failed one", always, func(in *Input) {
			in.Checks.List = []forge.Check{{Name: "a", Done: true, Conclusion: forge.Failure}, {Name: "b"}}
		}, CIPending},
		{"a list of files with no file in it", always, func(in *Input) { in.Files.Set.Files = nil }, Unreadable},
		{"a job that waits for a person to start it", always, func(in *Input) {
			in.Checks.List = append(in.Checks.List, forge.Check{Name: "approve", Done: true, Conclusion: forge.Skipped, Held: true})
		}, CIPending},
		{"no check and no verified done", always, func(in *Input) { in.Checks.List = nil }, NoCI},
		{"only skipped checks and no verified done", always, func(in *Input) {
			in.Checks.List = []forge.Check{{Name: "a", Done: true, Conclusion: forge.Skipped}, {Name: "b", Done: true, Conclusion: forge.Neutral}}
		}, NoCI},
		{"a base that cannot be read", always, func(in *Input) { in.BaseChecks = &Checks{} }, Unreadable},
		{"a failed check at the head of the base", always, func(in *Input) {
			in.BaseChecks.List = []forge.Check{{Name: "verify", Done: true, Conclusion: forge.Failure}}
		}, BaseRed},
		// The review.
		{"no review note", always, func(in *Input) { in.Review = nil }, ReviewPending},
		{"a review of another commit", always, func(in *Input) { in.Review.SHA = "abc" }, ReviewPending},
		{"a review of another change request", always, func(in *Input) { in.Review.CR = 8 }, ReviewPending},
		{"a review that gave no answer", always, func(in *Input) { in.Review.Result = marker.ResultError }, ReviewError},
		{"a review with a value that is none of the fixed ones", always, func(in *Input) { in.Review.Critical = "maybe" }, ReviewError},
		{"a review without the count of findings", always, func(in *Input) { in.Review.Blocking = nil }, ReviewError},
		{"a review with a finding that stops a merge", always, func(in *Input) { in.Review.Blocking = intp(1) }, Blocking},
		{"a review that names the floor", always, func(in *Input) { in.Review.Floor = marker.Yes }, Floor},
		// The floor of the paths.
		{"a workflow of the CI", always, func(in *Input) {
			in.Files = files(forge.ChangedFile{Path: ".github/workflows/ci.yml", Added: 1})
		}, Floor},
		{"a new symbolic link", always, func(in *Input) {
			in.Files = files(forge.ChangedFile{Path: "docs/link", Added: 1, Special: true})
		}, Floor},
		{"a path of protected_paths_extra", always, func(in *Input) {
			in.ProtectedExtra = []string{"deploy/"}
			in.Files = files(forge.ChangedFile{Path: "deploy/prod.yaml", Added: 1})
		}, Floor},
		// A cycle no person took part in.
		{"the issue of a scheduled check without a person's comment", always, func(in *Input) { in.CheckIssue = true }, Unattended},
		// The conditions of auto.
		{"rules that are not read", auto, func(in *Input) { in.Rules = &Rules{State: RulesBad} }, RulesInvalid},
		{"a path a person merges", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{HumanPaths: []string{"migrations/**"}})
			in.Files = files(forge.ChangedFile{Path: "migrations/0007.sql", Added: 3})
		}, HumanPaths},
		{"a path a person merges, written in another case", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{HumanPaths: []string{"migrations/**"}})
			in.Files = files(forge.ChangedFile{Path: "Migrations/0007.SQL", Added: 3})
		}, HumanPaths},
		{"a file renamed out of a path a person merges", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{HumanPaths: []string{"migrations/**"}})
			in.Files = files(forge.ChangedFile{Path: "old/0007.sql", Previous: "migrations/0007.sql"})
		}, HumanPaths},
		{"more lines than max_lines", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{MaxLines: intp(300)})
			in.Files = files(forge.ChangedFile{Path: "src/a.go", Added: 250, Removed: 150})
		}, TooLarge},
		{"more files than max_files", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{MaxFiles: intp(1)})
			in.Files = files(forge.ChangedFile{Path: "src/a.go", Added: 1}, forge.ChangedFile{Path: "src/b.go", Added: 1})
		}, TooLarge},
		{"a file renamed out of free_paths still counts", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{FreePaths: []string{"docs/**"}, MaxFiles: intp(0)})
			in.Files = files(forge.ChangedFile{Path: "src/a.md", Previous: "docs/a.md"})
		}, TooLarge},
		{"a review that says the change is critical", auto, func(in *Input) { in.Review.Critical = marker.Yes }, Critical},
		{"a review that is not sure", auto, func(in *Input) { in.Review.Critical = marker.Unsure }, Critical},
		{"a review that sees more than one purpose", auto, func(in *Input) { in.Review.Single = marker.No }, NotSingle},
		{"a change of no file under rules that free every path", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{FreePaths: []string{"**"}})
			in.Files = files()
			in.Review.Critical = marker.Unsure
		}, Unreadable},
		// A level the gate does not cover.
		{"a project a person merges", config.MergeNever, func(in *Input) {}, NotTarget},
		{"a project without the setting", "", func(in *Input) {}, NotTarget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := passing(tc.level)
			tc.change(&in)
			if v := Judge(in); v.Merge || v.Reason != tc.want || v.Need != NeedNothing {
				t.Fatalf("Judge = %+v, want a hold for %s", v, tc.want)
			}
		})
	}
}

// Each case changes a passing change request in a way that leaves it one the gate merges.
func TestWhatDoesNotHoldAChange(t *testing.T) {
	always, auto := config.MergeAlways, config.MergeAuto
	for _, tc := range []struct {
		name   string
		level  config.Merge
		change func(in *Input)
	}{
		{"no check, and a done the agent verified", always, func(in *Input) {
			in.Checks.List = nil
			in.Done.Verify = marker.VerifyPassed
		}},
		{"a skipped check beside a passed one", always, func(in *Input) {
			in.Checks.List = append(in.Checks.List, forge.Check{Name: "deploy", Done: true, Conclusion: forge.Skipped},
				forge.Check{Name: "lint", Done: true, Conclusion: forge.Neutral})
		}},
		{"a base whose checks still run", always, func(in *Input) { in.BaseChecks.List = []forge.Check{{Name: "verify"}} }},
		{"a base without checks", always, func(in *Input) { in.BaseChecks.List = nil }},
		{"a cancelled check at the head of the base", always, func(in *Input) {
			in.BaseChecks.List = []forge.Check{{Name: "verify", Done: true, Conclusion: forge.Cancelled}}
		}},
		{"the issue of a scheduled check a person commented on", always, func(in *Input) { in.CheckIssue, in.Attended = true, true }},
		// always asks for neither the rules nor the review's view of the change.
		{"always: a review that says the change is critical", always, func(in *Input) { in.Review.Critical = marker.Yes }},
		{"always: a review that sees more than one purpose", always, func(in *Input) { in.Review.Single = marker.No }},
		{"always: rules that would hold the change", always, func(in *Input) {
			in.Rules = rules(mergerules.Rules{HumanPaths: []string{"**"}, MaxLines: intp(0)})
		}},
		{"always: rules that are not read", always, func(in *Input) { in.Rules = &Rules{State: RulesBad} }},
		// auto.
		{"auto: no rules file", auto, func(in *Input) { in.Rules = &Rules{State: RulesNone} }},
		{"auto: as many lines as max_lines", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{MaxLines: intp(12), MaxFiles: intp(1)})
		}},
		{"auto: lines of free_paths are not counted", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{FreePaths: []string{"docs/**"}, MaxLines: intp(12), MaxFiles: intp(1)})
			in.Files = files(forge.ChangedFile{Path: "src/a.go", Added: 10, Removed: 2}, forge.ChangedFile{Path: "docs/a.md", Added: 900})
		}},
		{"auto: only files of free_paths, with an unsure review", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{FreePaths: []string{"docs/**"}, MaxLines: intp(0), MaxFiles: intp(0)})
			in.Files = files(forge.ChangedFile{Path: "docs/a.md", Added: 900}, forge.ChangedFile{Path: "docs/b/c.md", Previous: "docs/c.md"})
			in.Review.Critical, in.Review.Single = marker.Unsure, marker.No
		}},
		{"auto: free_paths keep their case", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{FreePaths: []string{"Docs/**"}, MaxFiles: intp(1)})
			in.Files = files(forge.ChangedFile{Path: "docs/a.md", Added: 1})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := passing(tc.level)
			tc.change(&in)
			if v := Judge(in); !v.Merge || v.Reason != "" || v.Need != NeedNothing {
				t.Fatalf("Judge = %+v, want a merge", v)
			}
		})
	}
}

// When several conditions are not met, the reason is that of the first in the order of the table.
func TestTheFirstReasonInOrderIsGiven(t *testing.T) {
	all := func() Input {
		in := passing(config.MergeAuto)
		in.Instructed = true
		in.Done.Origin = marker.OriginOutside
		in.Change.State = forge.ChangeRequestState{State: forge.CROpen, Head: "def", Base: "release", Conflict: true, Computing: true}
		in.Files = &Files{}
		in.Checks.List = []forge.Check{{Name: "a"}, {Name: "b", Done: true, Conclusion: forge.Failure}}
		in.BaseChecks.List = []forge.Check{{Name: "a", Done: true, Conclusion: forge.Failure}}
		in.Review = nil
		in.CheckIssue = true
		in.Rules = &Rules{State: RulesBad}
		return in
	}
	steps := []struct {
		want string
		fix  func(in *Input)
	}{
		{Instruction, func(in *Input) { in.Instructed = false }},
		{Pushed, func(in *Input) { in.Done.Origin = "" }},
		{WrongBase, func(in *Input) { in.Change.State.Base = "main" }},
		{Conflict, func(in *Input) { in.Change.State.Conflict = false }},
		{Computing, func(in *Input) { in.Change.State.Computing = false }},
		{Unreadable, func(in *Input) {
			in.Files = files(forge.ChangedFile{Path: "AGENTS.md", Added: 1}, forge.ChangedFile{Path: "migrations/1.sql", Added: 500})
		}},
		{CIPending, func(in *Input) { in.Checks.List = in.Checks.List[1:] }},
		{CIFailed, func(in *Input) { in.Checks.List = []forge.Check{{Name: "b", Done: true, Conclusion: forge.Skipped}} }},
		{NoCI, func(in *Input) { in.Done.Verify = marker.VerifyPassed }},
		{BaseRed, func(in *Input) { in.BaseChecks.List = nil }},
		{ReviewPending, func(in *Input) {
			in.Review = review("def", 9, 2, marker.Yes, marker.Yes, marker.No)
			in.Review.Result = marker.ResultError
		}},
		{ReviewError, func(in *Input) { in.Review.Result = marker.ResultOK }},
		{Blocking, func(in *Input) { in.Review.Blocking = intp(0) }},
		{Floor, func(in *Input) { in.Review.Floor = marker.No }},
		// The floor of the paths still holds it: AGENTS.md.
		{Floor, func(in *Input) { in.Files.Set.Files = in.Files.Set.Files[1:] }},
		{Unattended, func(in *Input) { in.Attended = true }},
		{RulesInvalid, func(in *Input) {
			in.Rules = rules(mergerules.Rules{HumanPaths: []string{"migrations"}, MaxLines: intp(300)})
		}},
		{HumanPaths, func(in *Input) { in.Rules.Rules.HumanPaths = nil }},
		{TooLarge, func(in *Input) { in.Rules.Rules.MaxLines = nil }},
		{Critical, func(in *Input) { in.Review.Critical = marker.No }},
		{NotSingle, func(in *Input) { in.Review.Single = marker.Yes }},
	}
	in := all()
	for i, s := range steps {
		if v := Judge(in); v.Merge || v.Reason != s.want || v.Need != NeedNothing {
			t.Fatalf("step %d: Judge = %+v, want a hold for %s", i, v, s.want)
		}
		s.fix(&in)
	}
	if v := Judge(in); !v.Merge {
		t.Fatalf("with every condition met: Judge = %+v, want a merge", v)
	}
}

// The gate asks for what it has not been given, one read at a time and in the order of the conditions, and for
// nothing once a condition is not met.
func TestTheGateAsksOnlyForTheReadsItNeeds(t *testing.T) {
	full := passing(config.MergeAuto)
	in := full
	in.Change, in.Files, in.Checks, in.BaseChecks, in.Rules = nil, nil, nil, nil, nil
	var asked []Need
	for range 10 {
		v := Judge(in)
		if v.Need == NeedNothing {
			if !v.Merge {
				t.Fatalf("Judge = %+v, want a merge after the reads", v)
			}
			break
		}
		if v.Merge || v.Reason != "" {
			t.Fatalf("Judge = %+v: a verdict together with a read to make", v)
		}
		asked = append(asked, v.Need)
		switch v.Need {
		case NeedChange:
			in.Change = full.Change
		case NeedFiles:
			in.Files = full.Files
		case NeedChecks:
			in.Checks = full.Checks
		case NeedBaseChecks:
			in.BaseChecks = full.BaseChecks
		case NeedRules:
			in.Rules = full.Rules
		}
	}
	want := []Need{NeedChange, NeedFiles, NeedChecks, NeedBaseChecks, NeedRules}
	if len(asked) != len(want) {
		t.Fatalf("asked for %v, want %v", asked, want)
	}
	for i := range want {
		if asked[i] != want[i] {
			t.Fatalf("asked for %v, want %v", asked, want)
		}
	}

	// A condition of the thread that is not met needs no read.
	in = passing(config.MergeAuto)
	in.Change, in.Files, in.Checks, in.BaseChecks, in.Rules = nil, nil, nil, nil, nil
	in.Instructed = true
	if v := Judge(in); v.Need != NeedNothing || v.Reason != Instruction {
		t.Errorf("after an instruction: Judge = %+v, want a hold without a read", v)
	}
	// A change request that conflicts is not read further.
	in.Instructed = false
	in.Change = &Change{OK: true, State: forge.ChangeRequestState{State: forge.CROpen, Head: "def", Base: "main", Conflict: true}}
	if v := Judge(in); v.Need != NeedNothing || v.Reason != Conflict {
		t.Errorf("with a conflict: Judge = %+v, want a hold without a read", v)
	}
	// always never asks for the rules.
	in = passing(config.MergeAlways)
	in.Rules = nil
	if v := Judge(in); !v.Merge || v.Need != NeedNothing {
		t.Errorf("always without rules: Judge = %+v, want a merge", v)
	}
}

// A merge verdict says what it rests on, for the record the gate leaves on the change request: how the rules bore
// on the change, its size, and the checks that passed.
func TestAMergeVerdictSaysWhatItRestsOn(t *testing.T) {
	always, auto := config.MergeAlways, config.MergeAuto
	for _, tc := range []struct {
		name   string
		level  config.Merge
		change func(in *Input)
		want   Basis
	}{
		{"always", always, func(in *Input) {}, Basis{Rules: RulesNotAsked, Files: 1, Lines: 12, Passed: 1}},
		{"auto without a rules file", auto, func(in *Input) {}, Basis{Rules: RulesAbsent, Files: 1, Lines: 12, Passed: 1}},
		{"auto within the rules", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{MaxLines: intp(300)})
			in.Checks.List = append(in.Checks.List, ok("lint"), forge.Check{Name: "deploy", Done: true, Conclusion: forge.Skipped})
		}, Basis{Rules: RulesWithin, Files: 1, Lines: 12, Passed: 2}},
		{"auto with only free paths", auto, func(in *Input) {
			in.Rules = rules(mergerules.Rules{FreePaths: []string{"docs/**"}})
			in.Files = files(forge.ChangedFile{Path: "docs/a.md", Added: 40}, forge.ChangedFile{Path: "docs/b.md", Removed: 2})
		}, Basis{Rules: RulesFree, Files: 2, Lines: 42, Passed: 1}},
		{"no check, and a done the agent verified", always, func(in *Input) {
			in.Checks.List = nil
			in.Done.Verify = marker.VerifyPassed
		}, Basis{Rules: RulesNotAsked, Files: 1, Lines: 12, Verified: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := passing(tc.level)
			tc.change(&in)
			v := Judge(in)
			if !v.Merge || v.Basis == nil || *v.Basis != tc.want {
				t.Fatalf("Judge = %+v with basis %+v, want a merge that rests on %+v", v, v.Basis, tc.want)
			}
		})
	}
	in := passing(auto)
	in.Review.Critical = marker.Yes
	if v := Judge(in); v.Merge || v.Basis != nil {
		t.Fatalf("a hold carries a basis: %+v", v)
	}
}
