package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/gatelog"
	"github.com/uskanda/switchboard/internal/gatestate"
	"github.com/uskanda/switchboard/internal/state"
)

// gateOff is why the merge gate of the inbox service judges nothing under cfg: inboxapi.GateStoppedConfig or
// GateStoppedShared; empty when it runs (ADR-089).
func gateOff(cfg *config.Config) string {
	switch {
	case !cfg.Inbox.MergeGate.On():
		return inboxapi.GateStoppedConfig
	case cfg.Inbox.Shared():
		return inboxapi.GateStoppedShared
	}
	return ""
}

// gateStatus writes the state of the merge gate as the configuration and the state directory d give it: whether it
// runs, the projects it covers with the levels it lowered, what it merged, and how many verdicts it has recorded.
// It reads no forge and asks no service.
func gateStatus(w io.Writer, cfg *config.Config, d state.Dir) error {
	st, stErr := gatestate.Open(d).Read()
	switch off := gateOff(cfg); {
	case off == inboxapi.GateStoppedConfig:
		fmt.Fprintln(w, "gate: off (inbox.merge_gate.enabled is false)")
	case off == inboxapi.GateStoppedShared:
		fmt.Fprintln(w, "gate: off (the inbox is shared with groups: inbox.auth names member_groups or admin_groups)")
	case stErr != nil:
		fmt.Fprintf(w, "gate: stopped (the state cannot be read: the gate merges nothing until %s is put right)\n", filepath.Join(d.Path, gatestate.File))
	case st.Stopped != nil:
		fmt.Fprintf(w, "gate: stopped since %s (on the page, or with switchboard inbox gate stop); switchboard inbox gate resume lets it merge again\n",
			st.Stopped.At.Local().Format("2006-01-02 15:04"))
	default:
		fmt.Fprintf(w, "gate: on (where merge_observe is false, it merges what meets every condition, at most %d change requests a day in one project)\n", cfg.Inbox.MergeGate.PerDay())
	}
	fmt.Fprintln(w, "  as the configuration file says now: a running inbox service takes inbox.merge_gate and inbox.auth when it starts")
	fmt.Fprintln(w, "projects:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	covered := 0
	for _, p := range cfg.Projects {
		l := p.MergeLevel()
		if l != config.MergeAlways && l != config.MergeAuto {
			continue
		}
		covered++
		var notes []string
		if p.MergeObserve {
			notes = append(notes, "merge_observe (records only: merge_observe: false lets the gate merge)")
		}
		if now := st.LevelOf(p.Ref, l); now != l {
			lowered, _ := st.Lowered(p.Ref)
			notes = append(notes, fmt.Sprintf("lowered to %s since %s (%s): switchboard inbox gate restore %s puts it back",
				now, lowered.At.Local().Format("2006-01-02 15:04"), gateCause(lowered), p.Ref))
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", p.Ref, l, strings.Join(notes, "; "))
	}
	tw.Flush()
	if covered == 0 {
		fmt.Fprintln(w, "  none: no project sets merge to always or auto")
	}
	// The state holds the merges of the last seven days (gatestate.Keep).
	day := 0
	for _, m := range st.Merges {
		if time.Since(m.At) < 24*time.Hour {
			day++
		}
	}
	fmt.Fprintf(w, "merged: %d change request(s) within 24 hours, %d within 7 days\n", day, len(st.Merges))
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, m := range st.Merges {
		sha := m.SHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		fmt.Fprintf(tw, "  %s\t#%d\t%s\t%s\t%s\n", m.Ref, m.CR, sha, m.Level, m.At.Local().Format("2006-01-02 15:04"))
	}
	tw.Flush()
	recs, err := gatelog.Read(d)
	commits := len(gatelog.Verdicts(recs))
	fmt.Fprintf(w, "records: %d verdict(s) of %d commit(s) in %s\n", len(recs), commits, filepath.Join(d.Path, gatelog.File))
	return errors.Join(stErr, err)
}

// gateCause says in words why the gate lowered a level: what went wrong after which change request.
func gateCause(d gatestate.Demotion) string {
	sigil := "#"
	if strings.HasPrefix(d.Ref, "gl:") {
		sigil = "!"
	}
	if d.Cause == gatestate.CauseRevert {
		return fmt.Sprintf("%s%d was reverted", sigil, d.CR)
	}
	return fmt.Sprintf("the CI of the base branch failed after %s%d", sigil, d.CR)
}

// gateRestore takes the lowered level of project away by writing the state directory d: the project goes by its
// configured merge again, and a running inbox service takes that up at its next listing. It is the only way to put
// a level back; the API and the page have none (ADR-089). A project that is not lowered is no error: the command
// then names those that are.
func gateRestore(w io.Writer, d state.Dir, project string) error {
	store := gatestate.Open(d)
	was, err := store.Restore(project)
	if err != nil {
		return err
	}
	if was == nil {
		fmt.Fprintf(w, "the level of %s was not lowered\n", project)
		st, err := store.Read()
		if err != nil {
			return err
		}
		if names := slices.Sorted(maps.Keys(st.Demoted)); len(names) > 0 {
			fmt.Fprintf(w, "lowered: %s\n", strings.Join(names, ", "))
		}
		return nil
	}
	// The project as the state names it, whatever the case it was typed in.
	name := gatestate.ProjectOf(was.Ref)
	d.Audit().Log("gate.restored", map[string]any{"project": name, "by": "cli"})
	fmt.Fprintf(w, "%s goes by its configured merge again (the gate had lowered it from %s to %s): a running inbox service takes it up at its next listing\n",
		name, was.From, was.Level)
	return nil
}

// inboxGateRestore runs switchboard inbox gate restore PROJECT. As stop and resume, it writes the state directory
// only and does not read the configuration file.
func inboxGateRestore(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("switchboard inbox gate restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.String("config", config.DefaultPath(), "configuration file (not read: this command writes the state directory only)")
	if err := parseInterspersed(fs, args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	} else if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: switchboard inbox gate restore PROJECT")
		return 2
	}
	d, err := stateDir()
	if err != nil {
		return fail(stderr, err)
	}
	if err := gateRestore(stdout, d, fs.Arg(0)); err != nil {
		return fail(stderr, err)
	}
	return 0
}

// gateStop stops the merge gate by writing the state directory d: a running inbox service takes it up before its
// next merge, and one started later starts stopped. It needs no service.
func gateStop(w io.Writer, d state.Dir) error {
	ran, err := gatestate.Open(d).Stop()
	if err != nil {
		return err
	}
	if !ran {
		fmt.Fprintln(w, "the merge gate was already stopped")
		return nil
	}
	d.Audit().Log("gate.stopped", map[string]any{"by": "cli"})
	fmt.Fprintln(w, "the merge gate is stopped: it merges and judges nothing, in any project, until switchboard inbox gate resume")
	return nil
}

// gateResume takes the stop away by writing the state directory d: a running inbox service judges and merges again
// from its next listing. It is the only way to resume the gate; the API and the page have none (ADR-089).
func gateResume(w io.Writer, d state.Dir) error {
	was, err := gatestate.Open(d).Resume()
	if err != nil {
		return err
	}
	if !was {
		fmt.Fprintln(w, "the merge gate was not stopped")
		return nil
	}
	d.Audit().Log("gate.resumed", map[string]any{"by": "cli"})
	fmt.Fprintln(w, "the merge gate runs again: a running inbox service judges and merges from its next listing")
	return nil
}

// inboxGateSwitch runs switchboard inbox gate stop or resume. Neither reads the configuration file: a running inbox
// service keeps the configuration it started with, so the gate must be stoppable while the file does not load.
// --config is taken, as every command takes it, and not read.
func inboxGateSwitch(name string, change func(io.Writer, state.Dir) error) func(args []string, stdout, stderr io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := flag.NewFlagSet("switchboard inbox gate "+name, flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.String("config", config.DefaultPath(), "configuration file (not read: this command writes the state directory only)")
		if err := parseInterspersed(fs, args); errors.Is(err, flag.ErrHelp) {
			return 0
		} else if err != nil {
			return 2
		} else if fs.NArg() != 0 {
			fmt.Fprintf(stderr, "usage: switchboard inbox gate %s\n", name)
			return 2
		}
		d, err := stateDir()
		if err != nil {
			return fail(stderr, err)
		}
		if err := change(stdout, d); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
}

func inboxGateStatus(args []string, stdout, stderr io.Writer) int {
	cfg, fs, code := parse("inbox gate status", args, stderr, nil)
	if code >= 0 {
		return code
	} else if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: switchboard inbox gate status [--config FILE]")
		return 2
	}
	d, err := stateDir()
	if err != nil {
		return fail(stderr, err)
	}
	if err := gateStatus(stdout, cfg, d); err != nil {
		return fail(stderr, err)
	}
	return 0
}

// gateReport writes the verdicts recorded in d beside what became of each change request, read with the clients of
// ci by forge kind: as a table, or with asJSON as a JSON array of the rows.
func gateReport(ctx context.Context, w io.Writer, d state.Dir, ci map[string]forge.CI, asJSON bool) error {
	recs, readErr := gatelog.Read(d)
	rows := gatelog.Report(ctx, recs, ci)
	if asJSON {
		if rows == nil {
			rows = []gatelog.Row{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rows); err != nil {
			return err
		}
		return readErr
	}
	gatelog.PrintReport(w, rows)
	return readErr
}

func inboxGateReport(args []string, stdout, stderr io.Writer) int {
	var asJSON bool
	cfg, fs, code := parse("inbox gate report", args, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&asJSON, "json", false, "write the rows as JSON")
	})
	if code >= 0 {
		return code
	} else if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: switchboard inbox gate report [--json] [--config FILE]")
		return 2
	}
	d, err := stateDir()
	if err != nil {
		return fail(stderr, err)
	}
	// The change requests are read as the inbox service reads them: with the inbox tokens.
	forges, err := connect(cfg).inboxForges("")
	if err != nil {
		return fail(stderr, err)
	}
	ci := map[string]forge.CI{}
	for kind, f := range forges {
		if c, ok := f.(forge.CI); ok {
			ci[kind] = c
		}
	}
	if err := gateReport(context.Background(), stdout, d, ci, asJSON); err != nil {
		return fail(stderr, err)
	}
	return 0
}
