package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/cli"
	"github.com/uskanda/switchboard/internal/config"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/forge/fake"
	"github.com/uskanda/switchboard/internal/gatelog"
	"github.com/uskanda/switchboard/internal/gatestate"
	"github.com/uskanda/switchboard/internal/instructions"
	"github.com/uskanda/switchboard/internal/state"
)

const gateProjects = `version: 1
host: {name: here}
forges:
  github: {token_ref: gh-agent, inbox_token_ref: gh-inbox, agent_identity: bot}
  gitlab: {base_url: "https://gl.test", token_ref: gl-agent, inbox_token_ref: gl-inbox, agent_identity: glbot}
trusted_authors: {github: [me], gitlab: [me]}
projects:
  - {ref: "gh:o/r", path: /src/r, host: here, merge: auto, merge_observe: true}
  - {ref: "gh:o/s", path: /src/s, host: here}
  - {ref: "gl:nas/b", path: /src/b, host: here, merge: always}
`

// The inbox service is given a merge gate that reads with the inbox token's clients, and is off when the
// configuration says so or shares the inbox with groups.
func TestInboxAPIHasAMergeGate(t *testing.T) {
	for _, tc := range []struct{ name, more, off string }{
		{"on", "", ""},
		{"off by the configuration", "inbox:\n  merge_gate: {enabled: false}\n", inboxapi.GateStoppedConfig},
		{"a shared inbox", inboxAuthSetting, inboxapi.GateStoppedShared},
		{"an inbox of its owner only", "inbox:\n  auth: {client_id: cid, client_secret_ref: switchboard/gitlab-oidc, owner: me}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := load(t, gateProjects+tc.more)
			gh := fake.New(nil)
			api, _ := inboxAPI(cfg, map[string]forge.Forge{forge.GitHub: gh}, instructions.Store{})
			if api.Gate == nil || api.Gate.Off != tc.off || api.Gate.Changes[forge.GitHub] != gh {
				t.Fatalf("gate = %+v, want off=%q reading with the inbox forge", api.Gate, tc.off)
			}
			// It writes its record with the same client, and takes the daily cap of the configuration.
			if api.Gate.Records[forge.GitHub] != gh || api.Gate.PerDay != config.DefaultMergesPerDay {
				t.Fatalf("gate = %+v, want the inbox forge for the records and the default cap", api.Gate)
			}
		})
	}
	cfg := load(t, gateProjects+"inbox:\n  merge_gate: {max_per_day: 3}\n")
	if api, _ := inboxAPI(cfg, map[string]forge.Forge{forge.GitHub: fake.New(nil)}, instructions.Store{}); api.Gate.PerDay != 3 {
		t.Fatalf("PerDay = %d, want the 3 of inbox.merge_gate.max_per_day", api.Gate.PerDay)
	}
}

// The gate is stopped and resumed on the host by writing the state directory, with or without a running service.
func TestTheGateIsStoppedAndResumedOnTheHost(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	store := gatestate.Open(d)
	var out bytes.Buffer
	if err := gateStop(&out, d); err != nil || !strings.Contains(out.String(), "the merge gate is stopped") {
		t.Fatalf("stop: %v\n%s", err, out.String())
	}
	if st, err := store.Read(); err != nil || st.Stopped == nil {
		t.Fatalf("after the stop: %+v, %v", st, err)
	}
	out.Reset()
	if err := gateStop(&out, d); err != nil || !strings.Contains(out.String(), "already stopped") {
		t.Fatalf("a second stop: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := gateStatus(&out, load(t, gateProjects), d); err != nil || !strings.Contains(out.String(), "gate: stopped") ||
		!strings.Contains(out.String(), "switchboard inbox gate resume") {
		t.Fatalf("status of a stopped gate: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := gateResume(&out, d); err != nil || !strings.Contains(out.String(), "the merge gate runs again") {
		t.Fatalf("resume: %v\n%s", err, out.String())
	}
	if st, err := store.Read(); err != nil || st.Stopped != nil {
		t.Fatalf("after the resume: %+v, %v", st, err)
	}
	out.Reset()
	if err := gateResume(&out, d); err != nil || !strings.Contains(out.String(), "was not stopped") {
		t.Fatalf("a second resume: %v\n%s", err, out.String())
	}
	// Both are written to the audit log.
	log, err := os.ReadFile(filepath.Join(d.Path, "audit.jsonl"))
	if err != nil || strings.Count(string(log), `"gate.stopped"`) != 1 || strings.Count(string(log), `"gate.resumed"`) != 1 {
		t.Fatalf("audit log: %v\n%s", err, log)
	}
}

func TestGateStatusShowsWhatTheGateMerged(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	store := gatestate.Open(d)
	now := time.Now()
	for _, m := range []gatestate.Merge{
		{Ref: "gh:o/r#50", CR: 9, SHA: "abc1234def", Level: "auto", At: now.Add(-2 * time.Hour)},
		{Ref: "gh:o/r#40", CR: 7, SHA: "0123456789", Level: "auto", At: now.Add(-30 * time.Hour)},
	} {
		if err := store.AddMerge(m); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := gateStatus(&out, load(t, gateProjects), d); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"gate: on", "merged: 1 change request(s) within 24 hours, 2 within 7 days", "gh:o/r#50", "#9", "abc1234"} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "recording only") {
		t.Errorf("status still says the gate only records:\n%s", got)
	}
	// A state the gate cannot read is said, as the service takes it: stopped.
	if err := os.WriteFile(filepath.Join(d.Path, gatestate.File), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := gateStatus(&out, load(t, gateProjects), d); err == nil || !strings.Contains(out.String(), "gate: stopped (the state cannot be read") {
		t.Fatalf("status over a broken state: %v\n%s", err, out.String())
	}
}

func TestGateStatusShowsTheProjectsTheGateCovers(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	l := gatelog.Open(d)
	for _, r := range []gatelog.Record{
		{Ref: "gh:o/r#1", CR: 9, SHA: "abc", Level: "auto", Verdict: gatelog.Hold, Reason: "ci_pending"},
		{Ref: "gh:o/r#1", CR: 9, SHA: "abc", Level: "auto", Verdict: gatelog.Merge},
	} {
		if err := l.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := gateStatus(&out, load(t, gateProjects), d); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"gate: on", "a running inbox service takes inbox.merge_gate and inbox.auth when it starts",
		"gh:o/r    auto    merge_observe", "gl:nas/b  always", "records: 2 verdict(s) of 1 commit(s) in " + d.Path} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "gh:o/s") {
		t.Errorf("status lists a project the gate does not cover:\n%s", got)
	}

	out.Reset()
	if err := gateStatus(&out, load(t, gateProjects+"inbox:\n  merge_gate: {enabled: false}\n"), d); err != nil || !strings.Contains(out.String(), "gate: off (inbox.merge_gate.enabled is false)") {
		t.Errorf("status of a gate turned off: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := gateStatus(&out, load(t, gateProjects+inboxAuthSetting), d); err != nil || !strings.Contains(out.String(), "gate: off (the inbox is shared with groups") {
		t.Errorf("status of a shared inbox: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := gateStatus(&out, load(t, bothForges), state.Dir{Path: t.TempDir()}); err != nil || !strings.Contains(out.String(), "none: no project sets merge") || !strings.Contains(out.String(), "records: 0 verdict(s)") {
		t.Errorf("status without a covered project: %v\n%s", err, out.String())
	}
}

func TestGateReportSetsTheRecordsBesideTheChangeRequests(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	l := gatelog.Open(d)
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	for _, r := range []gatelog.Record{
		{At: at, Ref: "gh:o/r#1", CR: 9, SHA: "abc", Level: "auto", Verdict: gatelog.Merge},
		{At: at, Ref: "gh:o/r#2", CR: 10, SHA: "old", Level: "auto", Verdict: gatelog.Hold, Reason: "critical"},
	} {
		if err := l.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	gh := fake.New(nil)
	gh.SetChange("o", "r", 9, fake.Change{Head: "abc", Merged: true})
	gh.SetChange("o", "r", 10, fake.Change{Head: "new"})
	ci := map[string]forge.CI{forge.GitHub: gh}

	var out bytes.Buffer
	if err := gateReport(context.Background(), &out, d, ci, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"merged as judged", "hold: critical", "open, with more commits", "gh:o/r: 2 commits judged; the gate would have merged 1 (1 merged as judged) and held 1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := gateReport(context.Background(), &out, d, ci, true); err != nil {
		t.Fatal(err)
	}
	var rows []gatelog.Row
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 2 || rows[0].Since != gatelog.MergedAsJudged || rows[1].Since != gatelog.OpenChanged || rows[1].Reason != "critical" {
		t.Fatalf("JSON rows = %+v (%v)\n%s", rows, err, out.String())
	}

	out.Reset()
	if err := gateReport(context.Background(), &out, state.Dir{Path: t.TempDir()}, ci, true); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("JSON of no record = %q (%v), want []", out.String(), err)
	}
}

func TestTheGateCommandsAreListedAndTakeNoArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := cli.Run([]string{"--help"}, &out, &errOut); code != 0 {
		t.Fatalf("help: exit code %d", code)
	}
	for _, name := range []string{"inbox gate status", "inbox gate report", "inbox gate stop", "inbox gate resume"} {
		if !strings.Contains(out.String(), name) {
			t.Errorf("help does not list %q", name)
		}
	}
	path := writeConfig(t)
	for _, args := range [][]string{{"inbox", "gate", "status", "x", "--config", path}, {"inbox", "gate", "report", "x", "--config", path},
		{"inbox", "gate", "stop", "x", "--config", path}, {"inbox", "gate", "resume", "x", "--config", path}} {
		errOut.Reset()
		if code := cli.Run(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage: switchboard inbox gate") {
			t.Errorf("%v: exit code %d, stderr %q; want a usage error", args, code, errOut.String())
		}
	}
}

// The stop does not read the configuration file: a running service keeps the configuration it started with and goes
// on merging, so the gate must be stoppable while the file does not load.
func TestTheGateIsStoppedWithAConfigurationThatDoesNotLoad(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nprojects: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := gatestate.Open(state.Dir{Path: state.DefaultDir()})
	var out, errOut bytes.Buffer
	if code := cli.Run([]string{"inbox", "gate", "stop", "--config", path}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "the merge gate is stopped") {
		t.Fatalf("stop: exit code %d\n%s%s", code, out.String(), errOut.String())
	}
	if st, err := store.Read(); err != nil || st.Stopped == nil {
		t.Fatalf("after the stop: %+v, %v", st, err)
	}
	out.Reset()
	if code := cli.Run([]string{"inbox", "gate", "resume", "--config", path}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "the merge gate runs again") {
		t.Fatalf("resume: exit code %d\n%s%s", code, out.String(), errOut.String())
	}
}

// lowerOnHost writes a state directory in which the gate merged a change request of project and lowered its level
// for the failed CI of the base branch.
func lowerOnHost(t *testing.T, d state.Dir, project string, configured config.Merge) {
	t.Helper()
	store := gatestate.Open(d)
	m := gatestate.Merge{Ref: project + "#50", CR: 9, SHA: "abc1234def", Landed: "m2", Base: "main", Level: string(configured), At: time.Now().Add(-time.Hour)}
	if err := store.AddMerge(m); err != nil {
		t.Fatal(err)
	}
	if d, err := store.Demote(m, configured, gatestate.CauseBaseCI, ""); err != nil || d == nil {
		t.Fatalf("Demote = %+v, %v", d, err)
	}
}

// A lowered level is put back on the host, by writing the state directory: the project goes by its configured merge
// again. It is written to the audit log.
func TestALoweredLevelIsPutBackOnTheHost(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	lowerOnHost(t, d, "gl:nas/b", config.MergeAlways)
	lowerOnHost(t, d, "gh:o/r", config.MergeAuto)
	store := gatestate.Open(d)
	var out bytes.Buffer
	if err := gateRestore(&out, d, "gl:nas/b"); err != nil || !strings.Contains(out.String(), "gl:nas/b goes by its configured merge again") {
		t.Fatalf("restore: %v\n%s", err, out.String())
	}
	st, err := store.Read()
	if err != nil || st.LevelOf("gl:nas/b", config.MergeAlways) != config.MergeAlways || st.LevelOf("gh:o/r", config.MergeAuto) != config.MergeNever {
		t.Fatalf("after the restore: %+v, %v", st.Demoted, err)
	}
	// A project that is not lowered: nothing changes, and the command names those that are.
	out.Reset()
	if err := gateRestore(&out, d, "gl:nas/b"); err != nil || !strings.Contains(out.String(), "the level of gl:nas/b was not lowered") || !strings.Contains(out.String(), "gh:o/r") {
		t.Fatalf("a second restore: %v\n%s", err, out.String())
	}
	log, err := os.ReadFile(filepath.Join(d.Path, "audit.jsonl"))
	if err != nil || strings.Count(string(log), `"gate.restored"`) != 1 || !strings.Contains(string(log), `"project":"gl:nas/b"`) || !strings.Contains(string(log), `"by":"cli"`) {
		t.Fatalf("audit log: %v\n%s", err, log)
	}
}

// status shows the level a project was lowered to beside its configured merge, why, and the command that puts it
// back.
func TestGateStatusShowsALoweredLevel(t *testing.T) {
	d := state.Dir{Path: t.TempDir()}
	lowerOnHost(t, d, "gl:nas/b", config.MergeAlways)
	var out bytes.Buffer
	if err := gateStatus(&out, load(t, gateProjects), d); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"gl:nas/b  always", "lowered to auto", "the CI of the base branch failed after !9", "switchboard inbox gate restore gl:nas/b"} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "gh:o/r    auto    merge_observe  lowered") {
		t.Errorf("status shows a project as lowered that is not:\n%s", got)
	}
}

// restore takes the project as its one argument, is listed, and does not read the configuration file.
func TestTheRestoreCommandTakesOneProject(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	d := state.Dir{Path: state.DefaultDir()}
	lowerOnHost(t, d, "gh:o/r", config.MergeAlways)
	var out, errOut bytes.Buffer
	if code := cli.Run([]string{"--help"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "inbox gate restore") {
		t.Fatalf("help does not list inbox gate restore (exit code %d)", code)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nprojects: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"inbox", "gate", "restore", "--config", path}, {"inbox", "gate", "restore", "gh:o/r", "gh:o/s", "--config", path}} {
		errOut.Reset()
		if code := cli.Run(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage: switchboard inbox gate restore PROJECT") {
			t.Errorf("%v: exit code %d, stderr %q; want a usage error", args, code, errOut.String())
		}
	}
	out.Reset()
	if code := cli.Run([]string{"inbox", "gate", "restore", "gh:o/r", "--config", path}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "gh:o/r goes by its configured merge again") {
		t.Fatalf("restore: exit code %d\n%s%s", code, out.String(), errOut.String())
	}
	if st, err := gatestate.Open(d).Read(); err != nil || len(st.Demoted) != 0 {
		t.Fatalf("after the restore: %+v, %v", st.Demoted, err)
	}
}
