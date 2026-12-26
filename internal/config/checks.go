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
		for j, cmd := range c.Commands {
			if strings.TrimSpace(cmd) == "" {
				errs = append(errs, fmt.Errorf("%s.commands[%d] is blank", at, j))
			}
		}
	}
	return errs
}
