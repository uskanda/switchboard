package gatelog

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
)

// What became of a change request since the gate judged a commit of it, in Row.Since.
const (
	MergedAsJudged = "merged"         // merged at the commit the gate judged
	MergedChanged  = "merged_changed" // merged after more commits
	Closed         = "closed"         // closed without a merge
	OpenAsJudged   = "open"           // open, at the commit the gate judged
	OpenChanged    = "open_changed"   // open, with more commits
	Unread         = "unread"         // the forge could not be read; Error says why
)

// Row is one verdict of the gate beside what became of its change request.
type Row struct {
	Record
	Since string `json:"since"`
	Error string `json:"error,omitempty"`
}

// Report sets the last verdict of each commit the gate judged beside the state of its change request now, read with
// the clients of ci by forge kind. A change request is read once. A row the forge could not be read for stays, as
// Unread.
func Report(ctx context.Context, records []Record, ci map[string]forge.CI) []Row {
	type read struct {
		st  *forge.ChangeRequestState
		err error
	}
	reads := map[string]read{}
	var rows []Row
	for _, rec := range Verdicts(records) {
		row := Row{Record: rec, Since: Unread}
		project, _, _ := strings.Cut(rec.Ref, "#")
		p, err := config.ParseRef(project)
		key := project + "#" + strconv.Itoa(rec.CR)
		r, done := reads[key]
		switch {
		case err != nil:
			r.err = err
		case done:
		case ci[p.Forge] == nil:
			r.err = fmt.Errorf("no client reads change requests of %s", project)
		default:
			r.st, r.err = ci[p.Forge].ChangeRequestHead(ctx, p.Owner, p.Repo, rec.CR)
			reads[key] = r
		}
		switch {
		case r.err != nil:
			row.Error = r.err.Error()
		case r.st == nil:
			row.Error = "the forge gave no state"
		case r.st.State == forge.CRMerged && r.st.Head == rec.SHA:
			row.Since = MergedAsJudged
		case r.st.State == forge.CRMerged:
			row.Since = MergedChanged
		case r.st.State == forge.CRClosed:
			row.Since = Closed
		case r.st.Head == rec.SHA:
			row.Since = OpenAsJudged
		default:
			row.Since = OpenChanged
		}
		rows = append(rows, row)
	}
	return rows
}

// sinceText says each Since in words.
var sinceText = map[string]string{
	MergedAsJudged: "merged as judged",
	MergedChanged:  "merged after more commits",
	Closed:         "closed without a merge",
	OpenAsJudged:   "open, as judged",
	OpenChanged:    "open, with more commits",
	Unread:         "not read",
}

// tallyText is sinceText as it reads after a count.
var tallyText = map[string]string{
	MergedAsJudged: "merged as judged",
	MergedChanged:  "merged after more commits",
	Closed:         "closed without a merge",
	OpenAsJudged:   "still open",
	OpenChanged:    "open with more commits",
	Unread:         "not read",
}

// PrintReport writes rows as a table, then for each project how many commits the gate merged, how many it would have
// merged in a project that only records, with what became of those, and how many it held.
func PrintReport(w io.Writer, rows []Row) {
	if len(rows) == 0 {
		fmt.Fprintln(w, "The gate has recorded no verdict yet.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ISSUE\tCHANGE\tCOMMIT\tLEVEL\tVERDICT\tSINCE")
	type tally struct {
		judged, merged, merge, hold int
		since                       map[string]int
	}
	tallies := map[string]*tally{}
	var projects []string
	for _, r := range rows {
		verdict := r.Verdict
		switch {
		case r.Verdict == Merge && r.Merged:
			verdict = "merged by the gate"
		case r.Reason != "":
			verdict += ": " + r.Reason
		}
		sha := r.SHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		fmt.Fprintf(tw, "%s\t#%d\t%s\t%s\t%s\t%s\n", r.Ref, r.CR, sha, r.Level, verdict, sinceText[r.Since])
		project, _, _ := strings.Cut(r.Ref, "#")
		t := tallies[project]
		if t == nil {
			t = &tally{since: map[string]int{}}
			tallies[project] = t
			projects = append(projects, project)
		}
		t.judged++
		switch {
		case r.Verdict == Merge && r.Merged:
			t.merged++
		case r.Verdict == Merge:
			t.merge++
			t.since[r.Since]++
		default:
			t.hold++
		}
	}
	tw.Flush()
	fmt.Fprintln(w)
	sort.Strings(projects)
	for _, p := range projects {
		t := tallies[p]
		noun := "commits"
		if t.judged == 1 {
			noun = "commit"
		}
		line := fmt.Sprintf("%s: %d %s judged; the gate ", p, t.judged, noun)
		if t.merged > 0 {
			line += fmt.Sprintf("merged %d, ", t.merged)
		}
		line += fmt.Sprintf("would have merged %d", t.merge)
		var parts []string
		for _, s := range []string{MergedAsJudged, MergedChanged, Closed, OpenAsJudged, OpenChanged, Unread} {
			if n := t.since[s]; n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", n, tallyText[s]))
			}
		}
		if len(parts) > 0 {
			line += " (" + strings.Join(parts, ", ") + ")"
		}
		fmt.Fprintf(w, "%s and held %d\n", line, t.hold)
	}
}
