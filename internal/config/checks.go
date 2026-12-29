package config

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/uskanda/switchboard/internal/cron"
)

// Check is one scheduled check of a project: commands run on the base branch at the times of a cron expression.
type Check struct {
	// Name tells the checks of a project apart. It names the worktree and the record, and marks the issue.
	Name string `yaml:"name"`
	// Schedule is a cron expression of five fields, on the host's local clock.
	Schedule string `yaml:"schedule"`
	// Commands are shell commands run in order, after the project's setup_command; the first that fails ends the check.
	Commands []string `yaml:"commands"`
	// OnFailure says what the agent starts by itself when the check fails: "" nothing (a person adds the start label),
	// "plan" a plan run (the plan label), "ready" what the ready label starts under the project's plan_first (ADR-088).
	OnFailure string `yaml:"on_failure"`
	// MaxStartsPerWeek bounds the runs the check starts by itself within seven days; left out, it is
	// DefaultCheckStarts. It is a pointer so that a written 0 is refused, not taken for the default.
	MaxStartsPerWeek *int `yaml:"max_starts_per_week"`
}

// The values of on_failure.
const (
	OnFailurePlan  = "plan"
	OnFailureReady = "ready"
)

// DefaultCheckStarts is max_starts_per_week when the file leaves it out.
const DefaultCheckStarts = 3

// StartLabel is the label the agent puts on the check's issue when it fails, or "" when it starts nothing.
func (c Check) StartLabel(n Labels) string {
	switch c.OnFailure {
	case OnFailurePlan:
		return n.Plan
	case OnFailureReady:
		return n.Ready
	}
	return ""
}

// StartLimit is how many runs the check may start by itself within seven days.
func (c Check) StartLimit() int {
	if c.MaxStartsPerWeek == nil {
		return DefaultCheckStarts
	}
	return *c.MaxStartsPerWeek
}

// maxCheckName keeps a check's name short enough for a file name and an issue title.
const maxCheckName = 40

// checkName allows single hyphens only: the marker of an issue is an HTML comment, which "--" would end.
var checkName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// checkChecks validates the checks of the project at key.
func checkChecks(key string, checks []Check) []error {
	var errs []error
	seen := map[string]bool{}
	for i, c := range checks {
		at := fmt.Sprintf("%s.checks[%d]", key, i)
		if !checkName.MatchString(c.Name) || len(c.Name) > maxCheckName {
			errs = append(errs, fmt.Errorf("%s.name must be lowercase letters, digits and single hyphens between them, at most %d characters, got %q", at, maxCheckName, c.Name))
		}
		if seen[c.Name] {
			errs = append(errs, fmt.Errorf("%s.name %q is used twice in the project", at, c.Name))
		}
		seen[c.Name] = true
		if _, err := cron.Parse(c.Schedule); err != nil {
			errs = append(errs, fmt.Errorf("%s.schedule %q: %w", at, c.Schedule, err))
		}
		if len(c.Commands) == 0 {
			errs = append(errs, fmt.Errorf("%s.commands needs at least one command", at))
		}
		if c.OnFailure != "" && c.OnFailure != OnFailurePlan && c.OnFailure != OnFailureReady {
			errs = append(errs, fmt.Errorf("%s.on_failure must be %q or %q, or left out, got %q", at, OnFailurePlan, OnFailureReady, c.OnFailure))
		}
		if c.MaxStartsPerWeek != nil && *c.MaxStartsPerWeek < 1 {
			errs = append(errs, fmt.Errorf("%s.max_starts_per_week must be 1 or more, got %d; leave on_failure out to start nothing", at, *c.MaxStartsPerWeek))
		}
		for j, cmd := range c.Commands {
			if strings.TrimSpace(cmd) == "" {
				errs = append(errs, fmt.Errorf("%s.commands[%d] is blank", at, j))
			}
		}
	}
	return errs
}
