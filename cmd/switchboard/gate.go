package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"text/tabwriter"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/gatelog"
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
// runs, the projects it covers, and how many verdicts it has recorded. It reads no forge and asks no service.
func gateStatus(w io.Writer, cfg *config.Config, d state.Dir) error {
	switch gateOff(cfg) {
	case inboxapi.GateStoppedConfig:
		fmt.Fprintln(w, "gate: off (inbox.merge_gate.enabled is false)")
	case inboxapi.GateStoppedShared:
		fmt.Fprintln(w, "gate: off (the inbox is shared with groups: inbox.auth names member_groups or admin_groups)")
	default:
		fmt.Fprintln(w, "gate: on, recording only (this version of switchboard merges nothing by itself)")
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
		observe := ""
		if p.MergeObserve {
			observe = "merge_observe"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", p.Ref, l, observe)
	}
	tw.Flush()
	if covered == 0 {
		fmt.Fprintln(w, "  none: no project sets merge to always or auto")
	}
	recs, err := gatelog.Read(d)
	commits := len(gatelog.Verdicts(recs))
	fmt.Fprintf(w, "records: %d verdict(s) of %d commit(s) in %s\n", len(recs), commits, filepath.Join(d.Path, gatelog.File))
	return err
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
