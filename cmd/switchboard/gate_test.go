package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/internal/cli"
	"github.com/uskanda/switchboard/internal/forge"
	"github.com/uskanda/switchboard/internal/forge/fake"
	"github.com/uskanda/switchboard/internal/gatelog"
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
		})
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
	for _, want := range []string{"gate: on, recording only", "a running inbox service takes inbox.merge_gate and inbox.auth when it starts",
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
	for _, name := range []string{"inbox gate status", "inbox gate report"} {
		if !strings.Contains(out.String(), name) {
			t.Errorf("help does not list %q", name)
		}
	}
	path := writeConfig(t)
	for _, args := range [][]string{{"inbox", "gate", "status", "x", "--config", path}, {"inbox", "gate", "report", "x", "--config", path}} {
		errOut.Reset()
		if code := cli.Run(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage: switchboard inbox gate") {
			t.Errorf("%v: exit code %d, stderr %q; want a usage error", args, code, errOut.String())
		}
	}
}
