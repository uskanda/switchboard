package config

import (
	"reflect"
	"strings"
	"testing"
)

func withChecks(checks string) string {
	return strings.Replace(valid, "    host: ubuntu-a\n  - ref", "    host: ubuntu-a\n    checks:\n"+checks+"  - ref", 1)
}

func TestChecksAreRead(t *testing.T) {
	c, err := Load(write(t, withChecks(`      - name: vuln-scan
        schedule: "0 3 * * *"
        commands: [make scan, make audit]
`)))
	if err != nil {
		t.Fatal(err)
	}
	want := []Check{{Name: "vuln-scan", Schedule: "0 3 * * *", Commands: []string{"make scan", "make audit"}}}
	if !reflect.DeepEqual(c.Projects[0].Checks, want) || c.Projects[1].Checks != nil || c.Labels.Check != "agent:check" {
		t.Fatalf("checks = %+v, %+v, label %q", c.Projects[0].Checks, c.Projects[1].Checks, c.Labels.Check)
	}
}

func TestWrongChecksAreRefused(t *testing.T) {
	for name, c := range map[string]struct{ checks, want string }{
		"name":         {"      - {name: Vuln Scan, schedule: '0 3 * * *', commands: [x]}\n", "checks[0].name"},
		"double dash":  {"      - {name: a--b, schedule: '0 3 * * *', commands: [x]}\n", "checks[0].name"},
		"no name":      {"      - {schedule: '0 3 * * *', commands: [x]}\n", "checks[0].name"},
		"twice":        {"      - {name: a, schedule: '0 3 * * *', commands: [x]}\n      - {name: a, schedule: '0 4 * * *', commands: [x]}\n", "used twice"},
		"schedule":     {"      - {name: a, schedule: '0 25 * * *', commands: [x]}\n", "checks[0].schedule"},
		"no schedule":  {"      - {name: a, commands: [x]}\n", "checks[0].schedule"},
		"no command":   {"      - {name: a, schedule: '0 3 * * *'}\n", "checks[0].commands"},
		"blank":        {"      - {name: a, schedule: '0 3 * * *', commands: ['']}\n", "checks[0].commands[0]"},
		"every (typo)": {"      - {name: a, every: 24h, commands: [x]}\n", "every"},
		"on_failure":   {"      - {name: a, schedule: '0 3 * * *', commands: [x], on_failure: go}\n", "checks[0].on_failure"},
		"starts":       {"      - {name: a, schedule: '0 3 * * *', commands: [x], max_starts_per_week: -1}\n", "checks[0].max_starts_per_week"},
		"no starts":    {"      - {name: a, schedule: '0 3 * * *', commands: [x], on_failure: plan, max_starts_per_week: 0}\n", "checks[0].max_starts_per_week"},
	} {
		if _, err := Load(write(t, withChecks(c.checks))); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

func TestCheckLabelMustNotBeAStateLabel(t *testing.T) {
	if _, err := Load(write(t, valid+"labels: {check: 'agent:ready'}\n")); err == nil || !strings.Contains(err.Error(), "labels.check") {
		t.Fatalf("err = %v", err)
	}
}

func TestACheckStartsNothingByItselfUnlessToldTo(t *testing.T) {
	c, err := Load(write(t, withChecks(`      - {name: a, schedule: '0 3 * * *', commands: [x]}
      - {name: b, schedule: '0 3 * * *', commands: [x], on_failure: plan}
      - {name: c, schedule: '0 3 * * *', commands: [x], on_failure: ready, max_starts_per_week: 1}
`)))
	if err != nil {
		t.Fatal(err)
	}
	ch, n := c.Projects[0].Checks, c.Labels
	if got := []string{ch[0].StartLabel(n), ch[1].StartLabel(n), ch[2].StartLabel(n)}; !reflect.DeepEqual(got, []string{"", "agent:plan", "agent:ready"}) {
		t.Errorf("start labels = %q", got)
	}
	if ch[1].StartLimit() != DefaultCheckStarts || ch[2].StartLimit() != 1 {
		t.Errorf("limits = %d, %d", ch[1].StartLimit(), ch[2].StartLimit())
	}
}
