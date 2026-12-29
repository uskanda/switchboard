package gatelog

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/uskanda/switchboard/internal/state"
)

func at(min int) time.Time { return time.Date(2026, 5, 1, 9, min, 0, 0, time.UTC) }

func TestRecordsAreKeptInOrderAcrossAnOpen(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	a := Record{At: at(0), Ref: "gh:o/r#3", CR: 9, SHA: "def", Level: "auto", Verdict: Hold, Reason: "ci_pending"}
	b := Record{At: at(5), Ref: "gh:o/r#3", CR: 9, SHA: "def", Level: "auto", Verdict: Merge}
	if err := Open(d).Append(a); err != nil {
		t.Fatal(err)
	}
	if err := Open(d).Append(b); err != nil {
		t.Fatal(err)
	}
	got, err := Read(d)
	if err != nil || !reflect.DeepEqual(got, []Record{a, b}) {
		t.Fatalf("Read = %+v, %v; want both records in order", got, err)
	}
	// The file holds what a record names and nothing else, one record a line.
	data, err := os.ReadFile(filepath.Join(d.Path, File))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"at":"2026-05-01T09:00:00Z","ref":"gh:o/r#3","cr":9,"sha":"def","level":"auto","verdict":"hold","reason":"ci_pending"}` + "\n" +
		`{"at":"2026-05-01T09:05:00Z","ref":"gh:o/r#3","cr":9,"sha":"def","level":"auto","verdict":"merge"}` + "\n"
	if string(data) != want {
		t.Errorf("the file is\n%s\nwant\n%s", data, want)
	}
	if st, err := os.Stat(filepath.Join(d.Path, File)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the file's mode is %v, %v; want 0600", st.Mode().Perm(), err)
	}
}

func TestReadWithoutAFileIsEmpty(t *testing.T) {
	got, err := Read(state.Dir{Path: t.TempDir()})
	if err != nil || len(got) != 0 {
		t.Fatalf("Read = %+v, %v; want nothing", got, err)
	}
}

// A line that is no record (the service was stopped while it wrote) is passed over and counted, not hidden.
func TestReadPassesOverABrokenLine(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	a := Record{At: at(0), Ref: "gh:o/r#3", CR: 9, SHA: "def", Level: "always", Verdict: Merge}
	if err := Open(d).Append(a); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(d.Path, File), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"at":"2026-05-01T09:0` + "\n\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := Open(d).Append(a); err != nil {
		t.Fatal(err)
	}
	got, err := Read(d)
	if len(got) != 2 || err == nil || !strings.Contains(err.Error(), "1 line") {
		t.Fatalf("Read = %+v, %v; want the two records and an error naming 1 line", got, err)
	}
}

// The gate would have merged a commit the first time it judged it so: what it found later, such as the change request
// a person merged meanwhile, does not make the commit one it held.
func TestACommitTheGateWouldHaveMergedStaysOne(t *testing.T) {
	recs := []Record{
		{At: at(0), Ref: "gh:o/r#3", CR: 9, SHA: "abc", Level: "auto", Verdict: Hold, Reason: "review_pending"},
		{At: at(1), Ref: "gh:o/r#3", CR: 9, SHA: "abc", Level: "auto", Verdict: Merge},
		{At: at(2), Ref: "gh:o/r#3", CR: 9, SHA: "abc", Level: "auto", Verdict: Hold, Reason: "base_red"},
		{At: at(3), Ref: "gh:o/r#3", CR: 9, SHA: "abc", Level: "auto", Verdict: Merge},
		{At: at(4), Ref: "gh:o/r#3", CR: 9, SHA: "abc", Level: "auto", Verdict: Hold, Reason: "not_open"},
	}
	if got := Verdicts(recs); len(got) != 1 || !reflect.DeepEqual(got[0], recs[1]) {
		t.Fatalf("Verdicts = %+v, want the first merge of the commit", got)
	}
}

func TestLastOfEachCommitIsItsVerdict(t *testing.T) {
	recs := []Record{
		{At: at(0), Ref: "gh:o/r#3", CR: 9, SHA: "abc", Level: "auto", Verdict: Hold, Reason: "ci_pending"},
		{At: at(1), Ref: "gh:o/r#4", CR: 10, SHA: "111", Level: "auto", Verdict: Merge},
		{At: at(2), Ref: "gh:o/r#3", CR: 9, SHA: "abc", Level: "auto", Verdict: Hold, Reason: "blocking"},
		{At: at(3), Ref: "gh:o/r#3", CR: 9, SHA: "def", Level: "auto", Verdict: Hold, Reason: "ci_pending"},
		{At: at(4), Ref: "gh:o/r#3", CR: 9, SHA: "def", Level: "auto", Verdict: Merge},
	}
	got := Verdicts(recs)
	want := []Record{recs[1], recs[2], recs[4]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Verdicts =\n%+v\nwant\n%+v", got, want)
	}
}
