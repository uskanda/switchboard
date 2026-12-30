// Package gatelog keeps what the merge gate decided (ADR-089): one line a verdict, in a file of the state directory.
// The owner reads them with switchboard inbox gate report, before letting the gate merge in a project that only
// records (merge_observe) and after. A record holds the issue, the change request, the commit, the level and the
// verdict, and no text of the issue or the change.
package gatelog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/uskanda/switchboard/internal/state"
)

// File is where the records are kept, inside the state directory.
const File = "inbox/gate-observe.jsonl"

// The verdicts of a Record.
const (
	Merge = "merge" // the gate would merge
	Hold  = "hold"  // it would not, for Reason
)

// Record is one verdict of the gate: when, on which issue, change request and commit, at which level of the
// project's merge, and what. Reason is why the gate would not merge, empty for Merge. Merged says that the gate
// merged the change request then; a Merge without it is one the gate would make in a project that only records.
type Record struct {
	At      time.Time `json:"at"`
	Ref     string    `json:"ref"`
	CR      int       `json:"cr"`
	SHA     string    `json:"sha"`
	Level   string    `json:"level"`
	Verdict string    `json:"verdict"`
	Reason  string    `json:"reason,omitempty"`
	Merged  bool      `json:"merged,omitempty"`
}

// Log adds records. It is safe for concurrent use.
type Log struct {
	dir state.Dir
	mu  sync.Mutex
}

// Open returns the log of d. The file is made by the first Append.
func Open(d state.Dir) *Log { return &Log{dir: d} }

// Append adds r at the end.
func (l *Log) Append(r Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	r.At = r.At.UTC()
	return l.dir.AppendJSON(File, r)
}

// Records returns the records of the log, as Read does.
func (l *Log) Records() ([]Record, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Read(l.dir)
}

// Read returns the records kept in d, oldest first; none when the file does not exist. Lines that are no record
// are passed over: the records are still returned, with an error that counts the lines.
func Read(d state.Dir) ([]Record, error) {
	data, err := os.ReadFile(filepath.Join(d.Path, File))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Record
	broken := 0
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var r Record
		if err := json.Unmarshal(line, &r); err != nil || r.Ref == "" || (r.Verdict != Merge && r.Verdict != Hold) {
			broken++
			continue
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("%s: %w", File, err)
	}
	if broken > 0 {
		return out, fmt.Errorf("%s: %d line(s) are no record and were passed over", File, broken)
	}
	return out, nil
}

// Verdicts returns one record for each commit of each change request, in the order of those records: the merge the
// gate made of it, if it made one; otherwise the first that says merge, since a gate that merges would have merged
// the commit then, whatever it found later; otherwise the last, the reason the gate ended on.
func Verdicts(records []Record) []Record {
	type key struct {
		ref, sha string
		cr       int
	}
	// rank orders what a commit's record says: a hold, a merge the gate would make, a merge it made.
	rank := func(r Record) int {
		switch {
		case r.Verdict == Merge && r.Merged:
			return 2
		case r.Verdict == Merge:
			return 1
		}
		return 0
	}
	last, best := map[key]int{}, map[key]int{}
	for i, r := range records {
		k := key{r.Ref, r.SHA, r.CR}
		// A later hold replaces a hold; nothing replaces a merge but the merge the gate then made.
		if n := rank(r); n > best[k] || (n == 0 && best[k] == 0) {
			last[k], best[k] = i, n
		}
	}
	var out []Record
	for i, r := range records {
		if last[key{r.Ref, r.SHA, r.CR}] == i {
			out = append(out, r)
		}
	}
	return out
}
