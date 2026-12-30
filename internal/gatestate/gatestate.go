// Package gatestate keeps what the merge gate of the inbox service must know after a restart (ADR-089): that it was
// stopped, what it merged, and the projects whose level it lowered. It is one file of the state directory. The inbox
// service and the command line (switchboard inbox gate stop, resume, restore) both change it, each from its own
// process, so every change reads the file again under a lock; nothing of it is kept in memory. Issue labels and
// comments are never used for it.
package gatestate

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/state"
)

// File is where the state is kept, inside the state directory.
const File = "inbox/gate.json"

// Keep is how long a merge is kept: the time the gate follows what became of it.
const Keep = 7 * 24 * time.Hour

// lockWait is how long a change waits for the other process to finish its own.
const lockWait = 5 * time.Second

// Stop is the mark of a gate that was stopped, by the page or the command line.
type Stop struct {
	At time.Time `json:"at"`
}

// Merge is one change request the gate merged: the issue, the change request, the commit merged, the commit that put
// on the base branch (empty when the forge did not say), the base branch, the level it was merged at, and when.
// Settled is when the CI of Landed was seen to have ended, or to have none; zero while the gate waits for it.
//
// Failed and Reverted are the causes this merge has lowered the level of its project for, each counted once: the CI
// of Landed failed, and the commit named in Reverted reverted the merge.
type Merge struct {
	Ref      string    `json:"ref"`
	CR       int       `json:"cr"`
	SHA      string    `json:"sha"`
	Landed   string    `json:"landed,omitempty"`
	Base     string    `json:"base,omitempty"`
	Level    string    `json:"level"`
	At       time.Time `json:"at"`
	Settled  time.Time `json:"settled,omitzero"`
	Failed   bool      `json:"failed,omitempty"`
	Reverted string    `json:"reverted,omitempty"`
}

// The causes of a Demotion.
const (
	CauseBaseCI = "base_ci" // the CI of what a merge of the gate put on the base branch failed
	CauseRevert = "revert"  // a commit on the base branch reverted a merge of the gate
)

// Demotion is the level the gate lowered a project to: the level, the one in effect before, the cause, the issue and
// the change request of the merge that was the cause, and when. It stays until it is taken away on the host
// (Store.Restore); the configuration does not change it.
type Demotion struct {
	Level string    `json:"level"`
	From  string    `json:"from"`
	Cause string    `json:"cause"`
	Ref   string    `json:"ref"`
	CR    int       `json:"cr"`
	At    time.Time `json:"at"`
}

// State is the content of the file. Demoted is keyed by project, as ProjectOf names it.
type State struct {
	Stopped *Stop               `json:"stopped,omitempty"`
	Merges  []Merge             `json:"merges,omitempty"`
	Demoted map[string]Demotion `json:"demoted,omitempty"`
}

// demotion finds the lowered level of project, whatever the case it is written in: a forge reads the names of a
// project so, and a project spelled anew in the configuration must not get its level back by that.
func (s State) demotion(project string) (key string, d Demotion, ok bool) {
	if d, ok := s.Demoted[project]; ok {
		return project, d, true
	}
	for key, d := range s.Demoted {
		if strings.EqualFold(key, project) {
			return key, d, true
		}
	}
	return "", Demotion{}, false
}

// Lowered is the level the gate lowered project to, and whether it lowered one.
func (s State) Lowered(project string) (Demotion, bool) {
	_, d, ok := s.demotion(project)
	return d, ok
}

// LevelOf is the level the gate goes by in project, whose merge is configured: the stricter of the configured one
// and the one the gate lowered it to.
func (s State) LevelOf(project string, configured config.Merge) config.Merge {
	if _, d, ok := s.demotion(project); ok {
		return configured.Stricter(config.Merge(d.Level))
	}
	return configured.Stricter(configured) // a value that is none of the levels reads as never
}

// ProjectOf is the project of an issue reference: "gh:o/r" of "gh:o/r#50".
func ProjectOf(ref string) string {
	if i := strings.LastIndexByte(ref, '#'); i >= 0 {
		return ref[:i]
	}
	return ref
}

// MergedSince counts the merges of project made at or after since.
func (s State) MergedSince(project string, since time.Time) int {
	n := 0
	for _, m := range s.Merges {
		if ProjectOf(m.Ref) == project && !m.At.Before(since) {
			n++
		}
	}
	return n
}

// Pending lists the merges of project the gate still waits on: those not settled.
func (s State) Pending(project string) []Merge {
	var out []Merge
	for _, m := range s.Merges {
		if ProjectOf(m.Ref) == project && m.Settled.IsZero() {
			out = append(out, m)
		}
	}
	return out
}

// Store reads and changes the state kept in one state directory.
type Store struct {
	Now func() time.Time // time.Now when nil

	dir state.Dir
}

// Open returns the store of d. The file is made by the first change.
func Open(d state.Dir) *Store { return &Store{dir: d} }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Read returns the state as the file holds it now, without the merges older than Keep; the empty state when there
// is no file. A file that cannot be read as a state is an error: whoever asks must not take it for a gate that runs.
func (s *Store) Read() (State, error) {
	var st State
	err := s.dir.ReadJSON(File, &st)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return State{}, fmt.Errorf("%s: %w", File, err)
	}
	s.forget(&st)
	return st, nil
}

// forget drops the merges older than Keep from st. A merge is no longer counted, waited on or shown from then on,
// whether or not a change has rewritten the file since.
func (s *Store) forget(st *State) {
	cut := s.now().Add(-Keep)
	st.Merges = slices.DeleteFunc(st.Merges, func(m Merge) bool { return m.At.Before(cut) })
}

// update changes the state under the lock: it reads the file, lets change alter the state, drops the merges older
// than Keep and writes the file. With lenient, a file that cannot be read is replaced by what change makes of the
// empty state.
func (s *Store) update(lenient bool, change func(*State)) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	st, err := s.Read()
	if err != nil && !lenient {
		return err
	}
	change(&st)
	s.forget(&st)
	return s.dir.WriteJSON(File, st)
}

// lock takes the lock of the file, waiting a while for another process that holds it.
func (s *Store) lock() (func(), error) {
	deadline := time.Now().Add(lockWait)
	for {
		unlock, err := s.dir.Lock("gate")
		if err == nil {
			return unlock, nil
		}
		if !errors.Is(err, state.ErrLocked) || time.Now().After(deadline) {
			return nil, fmt.Errorf("%s: %w", File, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Stop marks the gate as stopped, and reports whether it ran before. A gate already stopped keeps the time of its
// stop. It is taken even over a file that cannot be read, since it only narrows what the gate does.
func (s *Store) Stop() (ran bool, err error) {
	err = s.update(true, func(st *State) {
		if ran = st.Stopped == nil; ran {
			st.Stopped = &Stop{At: s.now().UTC()}
		}
	})
	return ran, err
}

// Resume takes the mark of a stop away, and reports whether there was one.
func (s *Store) Resume() (was bool, err error) {
	err = s.update(false, func(st *State) {
		was = st.Stopped != nil
		st.Stopped = nil
	})
	return was, err
}

// AddMerge keeps m, a merge the gate just made.
func (s *Store) AddMerge(m Merge) error {
	m.At = m.At.UTC()
	return s.update(false, func(st *State) { st.Merges = append(st.Merges, m) })
}

// SetLanded keeps landed as the commit the merge m put on the base branch.
func (s *Store) SetLanded(m Merge, landed string) error {
	return s.update(false, func(st *State) {
		for i := range st.Merges {
			if x := &st.Merges[i]; x.Ref == m.Ref && x.CR == m.CR && x.SHA == m.SHA && x.At.Equal(m.At) {
				x.Landed = landed
			}
		}
	})
}

// Demote lowers the level of the project of the merge m by one step, for cause: CauseBaseCI, or CauseRevert with by
// the commit that reverted the merge. configured is the project's merge in the configuration; the step is taken from
// the level in effect, the stricter of it and what the file holds. It returns the demotion, and nil when nothing was
// lowered: the merge was already counted for this cause, the state no longer keeps it, or the level is never
// already. The cause is kept on the merge in every case, so that it is counted once.
func (s *Store) Demote(m Merge, configured config.Merge, cause, by string) (*Demotion, error) {
	var out *Demotion
	err := s.update(false, func(st *State) {
		var x *Merge
		for i := range st.Merges {
			if c := &st.Merges[i]; c.Ref == m.Ref && c.CR == m.CR && c.SHA == m.SHA && c.At.Equal(m.At) {
				x = c
				break
			}
		}
		switch {
		case x == nil:
			return
		case cause == CauseBaseCI:
			if x.Failed {
				return
			}
			x.Failed = true
		case cause == CauseRevert:
			if x.Reverted != "" {
				return
			}
			x.Reverted = by
		default:
			return
		}
		project := ProjectOf(m.Ref)
		from := st.LevelOf(project, configured)
		if from == config.MergeNever {
			return
		}
		d := Demotion{Level: string(from.Lower()), From: string(from), Cause: cause, Ref: m.Ref, CR: m.CR, At: s.now().UTC()}
		if st.Demoted == nil {
			st.Demoted = map[string]Demotion{}
		}
		if key, _, ok := st.demotion(project); ok {
			delete(st.Demoted, key)
		}
		st.Demoted[project] = d
		out = &d
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Restore takes the lowered level of project away, so that the project goes by its configured merge again, and
// returns what was there; nil when its level was not lowered. project is matched whatever its case. What the merges
// were counted for stays: the cause that lowered the level does not lower it again.
func (s *Store) Restore(project string) (*Demotion, error) {
	var was *Demotion
	err := s.update(false, func(st *State) {
		for key, d := range st.Demoted {
			if strings.EqualFold(key, project) {
				was = &d
				delete(st.Demoted, key)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return was, nil
}

// Settle marks the merge m as no longer waited on, now.
func (s *Store) Settle(m Merge) error {
	return s.update(false, func(st *State) {
		for i := range st.Merges {
			if x := &st.Merges[i]; x.Ref == m.Ref && x.CR == m.CR && x.SHA == m.SHA && x.At.Equal(m.At) && x.Settled.IsZero() {
				x.Settled = s.now().UTC()
			}
		}
	})
}
