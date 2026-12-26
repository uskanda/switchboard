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
