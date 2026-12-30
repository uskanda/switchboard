// Package gate decides whether the merge gate merges the change request of a done issue (ADR-089). It reads no
// forge and no file: the inbox service hands it what it read, and Judge names the next read it needs. The gate
// decides by markers, the authors of comments, what the forge says of the change request, the changed files and
// their modes, the CI, the rules of the base branch and the configuration, and by no text a person or a run wrote.
package gate

import (
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/marker"
	"github.com/uskanda/switchboard/internal/mergerules"
)

// The reasons the gate does not merge a change request. Stopped, SharedInbox, Observe, DailyLimit, BasePending,
// Refused and Forbidden are given by the inbox service, around the judgment; the others by Judge, the first that
// applies in the order below.
const (
	Stopped     = "stopped"      // the switch for every project is off, or the gate was stopped
	SharedInbox = "shared_inbox" // the inbox is shared with groups
	Observe     = "observe"      // the project only records: the gate would merge
	DailyLimit  = "daily_limit"  // the project reached its merges of a day
	BasePending = "base_pending" // the CI of the base after the gate's last merge has not ended

	NoChangeRequest = "no_change_request" // the latest done post names no change request or no commit
	Edited          = "edited"            // someone else edited the done post or the review note
	Instruction     = "instruction"       // a trusted person commented after the done post
	Pushed          = "pushed"            // the commit was pushed from outside, or the head is not the done commit
	NotOpen         = "not_open"          // the change request is merged or closed
	WrongBase       = "wrong_base"        // the change request does not target the project's base branch
	Conflict        = "conflict"          // it conflicts with its base
	Computing       = "computing"         // the forge still computes whether it can be merged
	Unreadable      = "unreadable"        // the change request, its files, the CI or the base could not be read
	CIPending       = "ci_pending"        // a check of the done commit has not ended
	CIFailed        = "ci_failed"         // a check of the done commit did not pass
	NoCI            = "no_ci"             // no check passed, and the done is not one the agent verified
	BaseRed         = "base_red"          // a check at the head of the base branch failed
	ReviewPending   = "review_pending"    // no review note of this commit
	ReviewError     = "review_error"      // the review gave no answer, or a value that is none of the fixed ones
	Blocking        = "blocking"          // the review has a finding that stops a merge
	Floor           = "floor"             // the change touches the floor, by its paths or by the review's answer
	Unattended      = "unattended"        // the issue of a scheduled check no person took part in
	RulesInvalid    = "rules_invalid"     // the rules file could not be read, or is not in its form
	HumanPaths      = "human_paths"       // the change touches a path a person merges
	TooLarge        = "too_large"         // the change is over the size the rules allow
	Critical        = "critical"          // the review did not answer that the change is not critical
	NotSingle       = "not_single"        // the review did not answer that the change has one purpose

	Refused   = "refused"   // the forge refused the merge
	Forbidden = "forbidden" // the inbox token may not merge

	// NotTarget is the reason for a project the gate does not cover. The inbox service judges only the projects it
	// covers, so no listing shows it.
	NotTarget = "not_target"
)

// Need is a read Judge asks for.
type Need int

const (
	NeedNothing    Need = iota
	NeedChange          // where the change request stands (Input.Change)
	NeedFiles           // the files it changes (Input.Files)
	NeedChecks          // the checks of the done commit (Input.Checks)
	NeedBaseChecks      // the checks at the head of the base branch (Input.BaseChecks)
	NeedRules           // the rules file of the base branch (Input.Rules)
)

// Change is where the change request stands, as the forge says. OK is false when it could not be read.
type Change struct {
	OK    bool
	State forge.ChangeRequestState
}

// Files are the files the change request changes. OK is false when the forge did not give all of them with their
// modes.
type Files struct {
	OK  bool
	Set forge.ChangeSet
}

// Checks are the checks of a commit. OK is false when they could not be read; an empty List with OK is a commit
// without checks.
type Checks struct {
	OK   bool
	List []forge.Check
}

// The states of Rules.
const (
	RulesNone = iota // the base branch has no rules file
	RulesRead        // Rules holds the rules of the base branch
	RulesBad         // the file could not be read, or is not in its form
)

// Rules are the project's rules, read from the base branch.
type Rules struct {
	State int
	Rules *mergerules.Rules
}

// Input is what the gate judges one done issue by. The first part comes from the configuration and the issue's
// thread; the reads of the forge below it are nil until made, and Judge asks for each when it needs it.
type Input struct {
	// Level is the project's merge in effect: always or auto. BaseBranch is its base branch, and ProtectedExtra its
	// protected_paths_extra.
	Level          config.Merge
	BaseBranch     string
	ProtectedExtra []string

	// Done is the marker of the agent's latest done post, nil without one. Review is the marker of the agent's
	// latest review note after that post, nil without one.
	Done   *marker.Marker
	Review *marker.Marker
	// Edited is true when someone other than the agent and the trusted people last edited the done post or the
	// review note: what such a post says is not the agent's.
	Edited bool
	// Instructed is true when a trusted person commented after the done post.
	Instructed bool
	// CheckIssue is true for the issue of a scheduled check; Attended when a trusted person wrote a comment on the
	// issue that carries no marker of the agent.
	CheckIssue bool
	Attended   bool

	Change     *Change
	Files      *Files
	Checks     *Checks
	BaseChecks *Checks
	Rules      *Rules
}

// Verdict is what the gate decides: to merge, or not to and why. Need, when set, is the read Judge must be given
// before it can decide; Merge and Reason are then empty. Basis is set with Merge.
type Verdict struct {
	Merge  bool
	Reason string
	Need   Need
	Basis  *Basis
}

// How the project's rules bore on a change the gate merges, in Basis.Rules.
const (
	RulesNotAsked = "not_asked" // the level is always: the rules are not read
	RulesAbsent   = "absent"    // the base branch has no rules file
	RulesWithin   = "within"    // the change is within the rules
	RulesFree     = "free"      // every file is one of free_paths
)

// Basis is what a merge verdict rests on, for the record the gate leaves: how the rules bore on the change, the
// files and lines it changes, the checks of its commit that ended in success, and whether, with none, the done is
// one the agent verified. It holds counts and fixed words, and no text of the change.
type Basis struct {
	Rules    string
	Files    int
	Lines    int
	Passed   int
	Verified bool
}

func hold(reason string) Verdict { return Verdict{Reason: reason} }
func need(n Need) Verdict        { return Verdict{Need: n} }

// merge is the verdict to merge in, which rests on the rules as said.
func merge(in Input, rules string) Verdict {
	b := &Basis{Rules: rules, Files: len(in.Files.Set.Files)}
	for _, f := range in.Files.Set.Files {
		b.Lines += f.Added + f.Removed
	}
	for _, c := range in.Checks.List {
		if c.Done && c.Conclusion == forge.Success {
			b.Passed++
		}
	}
	b.Verified = b.Passed == 0
	return Verdict{Merge: true, Basis: b}
}

// Judge decides on in. A condition that is not met holds the change; nothing in in can make up for it. Whatever
// could not be read, or is not one of its fixed values, holds the change too.
func Judge(in Input) Verdict {
	if in.Level != config.MergeAlways && in.Level != config.MergeAuto {
		return hold(NotTarget)
	}
	// What the thread says, before any read of the forge.
	d := in.Done
	switch {
	case d == nil || d.CR <= 0 || d.SHA == "":
		return hold(NoChangeRequest)
	case in.Edited:
		return hold(Edited)
	case in.Instructed:
		return hold(Instruction)
	case d.Origin != "":
		// The commit did not pass the checks of the agent's own push (ADR-078). Any origin but the agent's holds.
		return hold(Pushed)
	}

	// The change request.
	switch c := in.Change; {
	case c == nil:
		return need(NeedChange)
	case !c.OK:
		return hold(Unreadable)
	case c.State.State != forge.CROpen:
		return hold(NotOpen)
	case c.State.Head != d.SHA:
		return hold(Pushed)
	case c.State.Base != in.BaseBranch || in.BaseBranch == "":
		return hold(WrongBase)
	case c.State.Conflict:
		return hold(Conflict)
	case c.State.Computing:
		return hold(Computing)
	}

	// Its files. They are judged below, after the CI and the review, but a list that cannot be read comes first.
	switch f := in.Files; {
	case f == nil:
		return need(NeedFiles)
	case !f.OK || len(f.Set.Files) == 0:
		// A list with no file in it is no list of a change: a forge gives one while it prepares the change request.
		return hold(Unreadable)
	case f.Set.Head != d.SHA:
		return hold(Pushed)
	case f.Set.Base != in.BaseBranch:
		return hold(WrongBase)
	}

	// The CI of the done commit.
	switch c := in.Checks; {
	case c == nil:
		return need(NeedChecks)
	case !c.OK:
		return hold(Unreadable)
	default:
		if r := ciReason(c.List, d.Verify == marker.VerifyPassed); r != "" {
			return hold(r)
		}
	}

	// The CI at the head of the base branch.
	switch c := in.BaseChecks; {
	case c == nil:
		return need(NeedBaseChecks)
	case !c.OK:
		return hold(Unreadable)
	default:
		for _, ch := range c.List {
			if ch.Failed() {
				return hold(BaseRed)
			}
		}
	}

	// The review.
	r := in.Review
	if r == nil || !r.IsReview() || r.SHA != d.SHA || r.CR != d.CR {
		return hold(ReviewPending)
	}
	blocking, answered := r.ReviewAnswer()
	switch {
	case !answered:
		return hold(ReviewError)
	case blocking > 0:
		return hold(Blocking)
	case r.Floor != marker.No:
		return hold(Floor)
	case touchesFloor(in.Files.Set.Files, in.ProtectedExtra):
		return hold(Floor)
	case in.CheckIssue && !in.Attended:
		return hold(Unattended)
	}
	if in.Level == config.MergeAlways {
		return merge(in, RulesNotAsked)
	}

	// The conditions of auto: the project's rules, and what the review says of the change.
	by := RulesAbsent
	switch ru := in.Rules; {
	case ru == nil:
		return need(NeedRules)
	case ru.State == RulesNone:
	case ru.State != RulesRead || ru.Rules == nil:
		return hold(RulesInvalid)
	default:
		reason, free := byRules(in.Files.Set.Files, ru.Rules)
		if reason != "" {
			return hold(reason)
		}
		if free {
			// Every file is one the project counts as not critical: the review's view of the change is not asked for.
			return merge(in, RulesFree)
		}
		by = RulesWithin
	}
	switch {
	case r.Critical != marker.No:
		return hold(Critical)
	case r.Single != marker.Yes:
		return hold(NotSingle)
	}
	return merge(in, by)
}

// ciReason is why the checks of the done commit hold the change, "" when they do not. A check passes when it ended
// in success, was skipped or is neutral; one that was cancelled, or ended in a way the gate does not know, did not
// pass. A commit none of whose checks ended in success is taken as without CI: it needs a done the agent verified.
func ciReason(checks []forge.Check, verified bool) string {
	passed, failed := false, false
	for _, c := range checks {
		switch {
		case !c.Done || c.Held:
			return CIPending
		case c.Conclusion == forge.Success:
			passed = true
		case c.Conclusion == forge.Skipped || c.Conclusion == forge.Neutral:
		default:
			failed = true
		}
	}
	switch {
	case failed:
		return CIFailed
	case !passed && !verified:
		return NoCI
	}
	return ""
}

// byRules applies the project's rules to the changed files. It returns the reason they hold the change ("" when
// they do not), and whether every file is one of free_paths. A renamed file is matched under both of its names: it
// is a path a person merges when either name is one, and free only when both are.
func byRules(files []forge.ChangedFile, r *mergerules.Rules) (reason string, free bool) {
	human, err := mergerules.Globs(r.HumanPaths, true)
	if err != nil {
		return RulesInvalid, false
	}
	freePaths, err := mergerules.Globs(r.FreePaths, false)
	if err != nil {
		return RulesInvalid, false
	}
	lines, counted := 0, 0
	for _, f := range files {
		if human.Match(f.Path) || (f.Previous != "" && human.Match(f.Previous)) {
			return HumanPaths, false
		}
		if freePaths.Match(f.Path) && (f.Previous == "" || freePaths.Match(f.Previous)) {
			continue
		}
		counted++
		lines += f.Added + f.Removed
	}
	if (r.MaxLines != nil && lines > *r.MaxLines) || (r.MaxFiles != nil && counted > *r.MaxFiles) {
		return TooLarge, false
	}
	return "", len(files) > 0 && counted == 0
}
