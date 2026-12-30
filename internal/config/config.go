// Package config loads and validates the switchboard configuration file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/uskanda/switchboard/internal/claudecode"
	"github.com/uskanda/switchboard/internal/secret"
)

// Config is the whole configuration file. Field comments name the YAML keys.
type Config struct {
	Version        int            `yaml:"version"`
	Host           Host           `yaml:"host"`
	Secrets        Secrets        `yaml:"secrets"`
	Forges         Forges         `yaml:"forges"`
	TrustedAuthors TrustedAuthors `yaml:"trusted_authors"`
	Labels         Labels         `yaml:"labels"`
	Comments       Comments       `yaml:"comments"`
	Claude         Claude         `yaml:"claude"`
	Agent          Agent          `yaml:"agent"`
	Projects       []Project      `yaml:"projects"`
	Relay          Relay          `yaml:"relay"`
	Notify         Notify         `yaml:"notify"`
	Plan           Plan           `yaml:"plan"`
	Inbox          Inbox          `yaml:"inbox"`
	Quota          Quota          `yaml:"quota"`

	// Path is the file the configuration was loaded from.
	Path string `yaml:"-"`
}

// Host names this machine; projects whose host matches run here.
type Host struct {
	Name string `yaml:"name"`
}

// Secrets controls where tokens may come from.
type Secrets struct {
	AllowEnv bool `yaml:"allow_env"`
}

// Forges holds the per-forge settings. A forge is configured when its token_ref is set; only the forges of the
// configured projects need to be.
type Forges struct {
	GitHub GitHub `yaml:"github"`
	GitLab GitLab `yaml:"gitlab"`
}

// GitHub is the GitHub forge setting.
type GitHub struct {
	TokenRef      string `yaml:"token_ref"`
	InboxTokenRef string `yaml:"inbox_token_ref"`
	AgentIdentity string `yaml:"agent_identity"`
	SearchScope   string `yaml:"search_scope"`
}

// GitLab is the GitLab forge setting. There is no search scope: the inbox reads the configured projects only.
type GitLab struct {
	BaseURL       string `yaml:"base_url"` // https://gitlab.com when empty
	TokenRef      string `yaml:"token_ref"`
	InboxTokenRef string `yaml:"inbox_token_ref"`
	AgentIdentity string `yaml:"agent_identity"`
}

// TrustedAuthors lists, per forge, the logins whose input is taken as an instruction.
type TrustedAuthors struct {
	GitHub []string `yaml:"github"`
	GitLab []string `yaml:"gitlab"`
}

// Labels are the names of the state labels. Ready, Plan and Go are the start labels: each means ready, and the one
// put on an issue decides whether its run plans first.
type Labels struct {
	Ready   string `yaml:"ready"`
	Plan    string `yaml:"plan"`
	Go      string `yaml:"go"`
	Running string `yaml:"running"`
	Waiting string `yaml:"waiting"`
	Done    string `yaml:"done"`
	// Check is the label of the issues the scheduled checks open. It is no state label: it stays while the state changes.
	Check string `yaml:"check"`
}

// Comments controls the comments the agent posts.
type Comments struct {
	Language     string `yaml:"language"`
	CheckCommand string `yaml:"check_command"`
}

// Claude controls how claude is started.
type Claude struct {
	Binary string `yaml:"binary"`
	Auth   string `yaml:"auth"`
}

// Agent controls the polling loop. With Relay set, the agent follows the relay's events and polls every
// ReconcileInterval while connected, every PollInterval while not.
type Agent struct {
	PollInterval      time.Duration `yaml:"poll_interval"`
	ReconcileInterval time.Duration `yaml:"reconcile_interval"`
	Timeout           time.Duration `yaml:"timeout"`
	MaxParallel       int           `yaml:"max_parallel"`
	// PreferPlan takes the plan runs out of the queue before the other runs (ADR-046).
	PreferPlan bool `yaml:"prefer_plan"`
	MaxTurns   int  `yaml:"max_turns"`
	// MaxFixAttempts caps the fix runs an issue gets from CI failures and rejected pushes before it waits; nil
	// means DefaultFixAttempts, 0 no automatic fixes.
	MaxFixAttempts *int        `yaml:"max_fix_attempts"`
	Relay          *AgentRelay `yaml:"relay"`
	// AllowToolsExtra are Claude Code permission rules added to the allow rules of every run that writes files, in
	// every project.
	AllowToolsExtra []string `yaml:"allow_tools_extra"`
	// LimitWait is how long the host waits after a run hit a usage limit whose reset time is unknown; 30m when unset.
	LimitWait time.Duration `yaml:"limit_wait"`
	// ResumeWithinSet is how soon after the post of a plan run the next plan run of the issue forks from its
	// session; nil means DefaultResumeWithin, 0 never.
	ResumeWithinSet *time.Duration `yaml:"resume_within"`
	// RetentionSet is how long the directory of a run (runs/<run-id>/: prompt.md, stream.jsonl) is kept after the run
	// last wrote to it; nil means DefaultRetention, 0 forever.
	RetentionSet *time.Duration `yaml:"retention"`
	// Model and Effort are the model and the effort level of every run; Plan and Fix override them for the plan runs
	// and the fix runs. The names stay free of any one coding agent's terms; empty leaves the choice to it.
	Model  string   `yaml:"model"`
	Effort string   `yaml:"effort"`
	Plan   RunModel `yaml:"plan"`
	Fix    RunModel `yaml:"fix"`
	// Review overrides them for the review runs, which read a done commit for the merge gate (ADR-089).
	Review RunModel `yaml:"review"`
	// Browser is the Chrome or Chromium switchboard shot runs (~/ expanded); empty looks for one on PATH. A plan run
	// is told about images only when a browser is found (ADR-069).
	Browser string `yaml:"browser"`
	// PlanWebFetch lets the plan runs read web pages with WebFetch, on any domain, unless a project says otherwise;
	// nil means on (ADR-074). The other runs never get WebFetch.
	PlanWebFetch *bool `yaml:"plan_web_fetch"`
}

// PlanWebFetchFor reports whether the plan runs of p may use WebFetch: p's plan_web_fetch, else agent.plan_web_fetch,
// else on.
func (a Agent) PlanWebFetchFor(p Project) bool {
	switch {
	case p.PlanWebFetch != nil:
		return *p.PlanWebFetch
	case a.PlanWebFetch != nil:
		return *a.PlanWebFetch
	}
	return true
}

// RunModel is a model and an effort level; an empty field takes the agent's default.
type RunModel struct {
	Model  string `yaml:"model"`
	Effort string `yaml:"effort"`
}

// RunKind tells the runs apart that may use another model.
type RunKind int

const (
	ImplementRun RunKind = iota // a direct run, or the implementation after an approved plan
	PlanRun
	FixRun    // fixes a CI failure, a rejected push, a conflict with the base, or what a review run found
	ReviewRun // reads a done commit for the merge gate, and changes nothing (ADR-089)
)

// ModelFor is the model and the effort level of a run of kind: its override, filled from the defaults.
func (a Agent) ModelFor(kind RunKind) RunModel {
	m := RunModel{}
	switch kind {
	case PlanRun:
		m = a.Plan
	case FixRun:
		m = a.Fix
	case ReviewRun:
		m = a.Review
	}
	if m.Model == "" {
		m.Model = a.Model
	}
	if m.Effort == "" {
		m.Effort = a.Effort
	}
	return m
}

// Quota caps what the runs of this host may cost a day and a month (local time), in US dollars, when claude uses an
// API key. A nil cap is no cap. The caps are checked before a run starts; a run is never stopped for them.
type Quota struct {
	DailyUSD   *float64 `yaml:"daily_usd"`
	MonthlyUSD *float64 `yaml:"monthly_usd"`
}

// Set reports whether a cap is configured.
func (q Quota) Set() bool { return q.DailyUSD != nil || q.MonthlyUSD != nil }

// DefaultFixAttempts is agent.max_fix_attempts when unset.
const DefaultFixAttempts = 2

// FixAttempts is how many fix runs an issue may get in a row.
func (a Agent) FixAttempts() int {
	if a.MaxFixAttempts == nil {
		return DefaultFixAttempts
	}
	return *a.MaxFixAttempts
}

// DefaultResumeWithin is agent.resume_within when unset: the time the prompt cache lasts (V53).
const DefaultResumeWithin = time.Hour

// ResumeWithin is how soon after a plan run's post the next plan run may fork from its session; 0 never.
func (a Agent) ResumeWithin() time.Duration {
	if a.ResumeWithinSet == nil {
		return DefaultResumeWithin
	}
	return *a.ResumeWithinSet
}

// DefaultRetention is agent.retention when unset: 30 days (DESIGN 8.2).
const DefaultRetention = 720 * time.Hour

// Retention is how long a run's directory is kept after the run last wrote to it; 0 forever.
func (a Agent) Retention() time.Duration {
	if a.RetentionSet == nil {
		return DefaultRetention
	}
	return *a.RetentionSet
}

// AgentRelay is where the agent subscribes: the relay's SSE URL and the token_ref of this host's bearer token.
type AgentRelay struct {
	URL      string `yaml:"url"`
	TokenRef string `yaml:"token_ref"`
}

// Plan controls the plan-first mode. ApproveWord starts the comment that approves a plan; /ok when unset.
type Plan struct {
	ApproveWord string `yaml:"approve_word"`
}

// Inbox controls the inbox service (switchboard inbox serve). RefreshInterval is how often it reads the forges
// again while a page listens for changes; 30s when unset, at least MinRefreshInterval. ProjectRoot is the directory
// the projects added from the web inbox are cloned under; adding is disabled without it. With Relay set, the
// service also follows the relay's events with a token of its own, and reads the forges again soon after each one.
// With Notify.FCM set, it reads the forges every RefreshInterval even with no page listening, and sends push
// notifications to the registered apps. ReadMode decides how often the listing reads the comments of each issue:
// ReadAdaptive (the default) reads an issue whose search result has not changed less and less often, up to every
// IdleInterval (30m when unset); ReadAlways reads every issue on every listing.
type Inbox struct {
	RefreshInterval time.Duration `yaml:"refresh_interval"`
	ReadMode        string        `yaml:"read_mode"`
	IdleInterval    time.Duration `yaml:"idle_interval"`
	ProjectRoot     string        `yaml:"project_root"`
	Relay           *AgentRelay   `yaml:"relay"`
	Notify          InboxNotify   `yaml:"notify"`
	// Auth, when set, makes the web inbox ask for a GitLab login (issue #15).
	Auth *InboxAuth `yaml:"auth"`
	// MergeGate holds the switch and the daily cap of the merge gate, for every project (ADR-089).
	MergeGate MergeGate `yaml:"merge_gate"`
}

// MergeGate is inbox.merge_gate: what holds for the merge gate of every project. Which projects the gate merges in
// is set per project (projects[].merge), never here.
type MergeGate struct {
	// Enabled, when false, keeps the gate from merging in any project; nil means on.
	Enabled *bool `yaml:"enabled"`
	// MaxPerDay caps the merges the gate makes in one project within 24 hours; nil means DefaultMergesPerDay.
	MaxPerDay *int `yaml:"max_per_day"`
}

// DefaultMergesPerDay is inbox.merge_gate.max_per_day when unset.
const DefaultMergesPerDay = 10

// On reports whether the gate may merge at all.
func (g MergeGate) On() bool { return g.Enabled == nil || *g.Enabled }

// PerDay is how many merges the gate may make in one project within 24 hours.
func (g MergeGate) PerDay() int {
	if g.MaxPerDay == nil {
		return DefaultMergesPerDay
	}
	return *g.MaxPerDay
}

// InboxAuth is the GitLab OpenID Connect application the inbox service logs people in with, and who may log in:
// the members of MemberGroups or AdminGroups (or of a group below one), and Owner. ClientSecretRef names the client
// secret in the Secret Service, as token_ref names a token.
type InboxAuth struct {
	ClientID        string   `yaml:"client_id"`
	ClientSecretRef string   `yaml:"client_secret_ref"`
	MemberGroups    []string `yaml:"member_groups"`
	AdminGroups     []string `yaml:"admin_groups"`
	Owner           string   `yaml:"owner"`
}

// Shared reports whether the inbox is shared with groups: inbox.auth names a group. The merge gate merges nothing in
// such an inbox (ADR-089).
func (i Inbox) Shared() bool {
	return i.Auth != nil && (len(i.Auth.MemberGroups) > 0 || len(i.Auth.AdminGroups) > 0)
}

// OwnerOnly reports whether Owner is the only one who may log in: no group is named (ADR-084).
func (a *InboxAuth) OwnerOnly() bool {
	return len(a.MemberGroups) == 0 && len(a.AdminGroups) == 0 && strings.TrimSpace(a.Owner) != ""
}

// ProjectAddEnabled reports whether projects may be added through the inbox service.
func (i Inbox) ProjectAddEnabled() bool { return i.ProjectRoot != "" }

// The read modes of the inbox listing (Inbox.ReadMode).
const (
	ReadAdaptive = "adaptive"
	ReadAlways   = "always"
)

// MinRefreshInterval keeps the inbox's reads well under GitHub's search limit of 30 a minute.
const MinRefreshInterval = 10 * time.Second

// Project is one repository. Ref is the configured "gh:owner/repo" or "gl:group/project"; Forge ("gh" or "gl"),
// Owner and Repo are parsed from it. On GitLab, Owner is the namespace and may hold subgroups.
type Project struct {
	Ref           string `yaml:"ref"`
	Path          string `yaml:"path"`
	Host          string `yaml:"host"`
	BaseBranch    string `yaml:"base_branch"`
	VerifyCommand string `yaml:"verify_command"`
	// SetupCommand is a shell command the agent runs in the worktree before every run starts claude, outside the run's
	// sandbox and with the verify command's environment: it fetches what the sandbox cannot (dependencies). Claude is
	// not allowed to run it (ADR-070).
	SetupCommand string `yaml:"setup_command"`
	// Checks are commands the agent runs on the base branch on a schedule. A failure opens or updates an issue (ADR-085).
	Checks              []Check  `yaml:"checks"`
	IncludeUntrusted    bool     `yaml:"include_untrusted"`
	ProtectedPathsExtra []string `yaml:"protected_paths_extra"`
	// PlanFirst is how the ready label starts: always with a plan that waits for approval before any change is made,
	// with a plan only when the run finds the issue unclear (auto), or never.
	PlanFirst PlanFirst `yaml:"plan_first"`
	// AllowToolsExtra are Claude Code permission rules added, after agent.allow_tools_extra, to the allow rules of
	// this project's runs that write files.
	AllowToolsExtra []string `yaml:"allow_tools_extra"`
	// PlanPrototype lets this project's plan runs edit the worktree to try a change out before they take its picture;
	// the edits are thrown away after the run (ADR-069).
	PlanPrototype bool `yaml:"plan_prototype"`
	// PlanWebFetch overrides agent.plan_web_fetch for this project: false keeps WebFetch away from its plan runs, as
	// for a project whose code is secret.
	PlanWebFetch *bool `yaml:"plan_web_fetch"`
	// MaxParallel caps the runs of this project at once, under agent.max_parallel; nil leaves only that cap.
	MaxParallel *int `yaml:"max_parallel"`
	// TokenRef and AgentIdentity, set together, replace the forge's agent token and identity for this project, as
	// with a GitLab project access token. The inbox never uses them.
	TokenRef      string `yaml:"token_ref"`
	AgentIdentity string `yaml:"agent_identity"`
	// Icon is the project's icon in the web inbox, in place of the forge's avatar: an https:// URL of an image, the
	// path of an image file (~/ is expanded), or one emoji. IconKind tells which.
	Icon string `yaml:"icon"`
	// Merge is who merges the done change requests of this project: MergeAlways, MergeAuto or MergeNever; a project
	// without the key has "", which is never. No key sets it for every project (ADR-089).
	Merge Merge `yaml:"merge"`
	// MergeObserve makes the merge gate only record what it would do in this project. It does nothing where Merge is
	// never. Load sets it from MergeObserveKey: a project the gate covers only records unless the file says
	// merge_observe: false, so that a forgotten line does not hand the merges over.
	MergeObserve bool `yaml:"-"`
	// MergeObserveKey is merge_observe as the file has it; nil when the key is absent.
	MergeObserveKey *bool `yaml:"merge_observe"`

	Forge string `yaml:"-"`
	Owner string `yaml:"-"`
	Repo  string `yaml:"-"`
}

// Merge is a project's merge: who merges its done change requests.
type Merge string

// The values of merge.
const (
	MergeAlways Merge = "always" // the gate merges what passes its checks
	MergeAuto   Merge = "auto"   // the gate merges only what also passes the project's rules and the review run's view
	MergeNever  Merge = "never"  // a person merges
)

// UnmarshalYAML reads always, auto or never. Anything else is an error that names the line, to which the loader adds
// the key (projects[2].merge).
func (m *Merge) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
		switch v := Merge(n.Value); v {
		case MergeAlways, MergeAuto, MergeNever:
			*m = v
			return nil
		}
	}
	return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: merge must be always, auto or never, not %q", n.Line, n.Value)}}
}

// rank orders the values of merge from the widest to the strictest. A value that is none of them is as strict as
// never: what the gate cannot read as a level lets nothing through.
func (m Merge) rank() int {
	switch m {
	case MergeAlways:
		return 0
	case MergeAuto:
		return 1
	}
	return 2
}

// Stricter returns the stricter of m and o: never before auto before always. A value that is none of the three comes
// out as never.
func (m Merge) Stricter(o Merge) Merge {
	switch max(m.rank(), o.rank()) {
	case 0:
		return MergeAlways
	case 1:
		return MergeAuto
	}
	return MergeNever
}

// Lower returns the level one step below m: auto below always, and never below everything else.
func (m Merge) Lower() Merge {
	if m == MergeAlways {
		return MergeAuto
	}
	return MergeNever
}

// MergeLevel is the project's merge, with never for a project that does not set it.
func (p Project) MergeLevel() Merge {
	if p.Merge == "" {
		return MergeNever
	}
	return p.Merge
}

// Reviewed reports whether a review run reads the done commits of the project: its merge is always or auto.
func (p Project) Reviewed() bool { return p.Merge == MergeAlways || p.Merge == MergeAuto }

// PlanFirst is a project's plan_first: how its ready label starts. The booleans of earlier versions are read as
// always (true) and never (false); a project without the key has "", which is never.
type PlanFirst string

// The values of plan_first.
const (
	PlanAlways PlanFirst = "always" // plan, and wait for the approval, as the plan label does
	PlanAuto   PlanFirst = "auto"   // plan, unless the first plan run finds the change small and clear (ADR-080)
	PlanNever  PlanFirst = "never"  // implement at once, as the go label does
)

// UnmarshalYAML reads always, auto, never, or the booleans of earlier versions.
func (p *PlanFirst) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!bool" {
		var b bool
		if err := n.Decode(&b); err != nil {
			return err
		}
		*p = PlanNever
		if b {
			*p = PlanAlways
		}
		return nil
	}
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
		switch v := PlanFirst(n.Value); v {
		case PlanAlways, PlanAuto, PlanNever:
			*p = v
			return nil
		}
	}
	return fmt.Errorf("line %d: plan_first must be always, auto or never (true and false still read as always and never), not %q", n.Line, n.Value)
}

// Mode is the value, with never for a project that does not set it.
func (p PlanFirst) Mode() PlanFirst {
	if p == "" {
		return PlanNever
	}
	return p
}

// Plans reports whether the ready label may start with a plan (always or auto): the plan_first of the boolean the
// inbox API still returns to older clients.
func (p PlanFirst) Plans() bool { return p == PlanAlways || p == PlanAuto }

// ParallelLimit is the project's own cap on runs at once, or 0 when it has none.
func (p Project) ParallelLimit() int {
	if p.MaxParallel == nil {
		return 0
	}
	return *p.MaxParallel
}

// FullName is "owner/repo".
func (p Project) FullName() string { return p.Owner + "/" + p.Repo }

// DefaultPath is $XDG_CONFIG_HOME/switchboard/config.yaml, with ~/.config when XDG_CONFIG_HOME is unset.
func DefaultPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(base, "switchboard", "config.yaml")
}

// tokenLike matches values that look like a forge token or a Telegram bot token. Such a value never belongs in the file.
var tokenLike = regexp.MustCompile(`^(ghp_|github_pat_|gho_|ghs_|ghu_|ghr_|glpat-|[0-9]{6,}:[A-Za-z0-9_-]{30,}$)`)

// Load reads, validates and completes the configuration at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read configuration: %w", err)
	}
	return parse(path, data)
}

// parse validates and completes the configuration data read from path.
func parse(path string, data []byte) (*Config, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if key := findTokenLike(&root, ""); key != "" {
		return nil, fmt.Errorf("%s: %s holds what looks like a token; never write a token in the configuration, store it in the Secret Service and name it with token_ref", path, key)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, nameKeys(err, &root))
	}
	_, written := scalarAt(&root, "plan", "approve_word")
	c.applyDefaults(written)
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Path = path
	return &c, nil
}

var errLine = regexp.MustCompile(`line (\d+): `)

// nameKeys rewrites the decoder's "line N: ..." messages so that each also names the key at that line.
func nameKeys(err error, root *yaml.Node) error {
	var te *yaml.TypeError
	if !errors.As(err, &te) {
		return err
	}
	msgs := make([]string, 0, len(te.Errors))
	for _, m := range te.Errors {
		if sub := errLine.FindStringSubmatch(m); sub != nil {
			var line int
			fmt.Sscanf(sub[1], "%d", &line)
			if key := keyAtLine(root, "", line); key != "" {
				m += " (" + key + ")"
			}
		}
		msgs = append(msgs, m)
	}
	return errors.New(strings.Join(msgs, "; "))
}

// keyAtLine returns the key path whose key or scalar value sits on line, or "".
func keyAtLine(n *yaml.Node, path string, line int) string {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			if k := keyAtLine(c, path, line); k != "" {
				return k
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i].Value
			if path != "" {
				key = path + "." + key
			}
			v := n.Content[i+1]
			if v.Kind == yaml.ScalarNode && (v.Line == line || n.Content[i].Line == line) {
				return key
			}
			if k := keyAtLine(v, key, line); k != "" {
				return k
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if k := keyAtLine(c, fmt.Sprintf("%s[%d]", path, i), line); k != "" {
				return k
			}
		}
	}
	return ""
}

// scalarAt returns the scalar at the key path under the document root, and whether it is there.
func scalarAt(root *yaml.Node, keys ...string) (string, bool) {
	n := root
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	for _, k := range keys {
		if n.Kind != yaml.MappingNode {
			return "", false
		}
		var next *yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == k {
				next = n.Content[i+1]
			}
		}
		if next == nil {
			return "", false
		}
		n = next
	}
	return n.Value, n.Kind == yaml.ScalarNode
}

// findTokenLike returns the key path of the first scalar that looks like a token, or "".
func findTokenLike(n *yaml.Node, path string) string {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			if k := findTokenLike(c, path); k != "" {
				return k
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i].Value
			if path != "" {
				key = path + "." + key
			}
			if k := findTokenLike(n.Content[i+1], key); k != "" {
				return k
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if k := findTokenLike(c, fmt.Sprintf("%s[%d]", path, i)); k != "" {
				return k
			}
		}
	case yaml.ScalarNode:
		if tokenLike.MatchString(n.Value) {
			return path
		}
	}
	return ""
}

// applyDefaults fills what the file left out. approveWritten says whether plan.approve_word was written, even as "",
// so that an empty word is refused rather than replaced.
func (c *Config) applyDefaults(approveWritten bool) {
	set := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	set(&c.Labels.Ready, "agent:ready")
	set(&c.Labels.Plan, "agent:plan")
	set(&c.Labels.Go, "agent:go")
	set(&c.Labels.Running, "agent:running")
	set(&c.Labels.Waiting, "agent:waiting")
	set(&c.Labels.Done, "agent:done")
	set(&c.Labels.Check, "agent:check")
	set(&c.Comments.Language, "en")
	if !approveWritten {
		c.Plan.ApproveWord = "/ok"
	}
	set(&c.Claude.Binary, "claude")
	set(&c.Claude.Auth, "subscription")
	set(&c.Forges.GitLab.BaseURL, "https://gitlab.com")
	c.Forges.GitLab.BaseURL = strings.TrimRight(c.Forges.GitLab.BaseURL, "/")
	if c.Inbox.RefreshInterval == 0 {
		c.Inbox.RefreshInterval = 30 * time.Second
	}
	set(&c.Inbox.ReadMode, ReadAdaptive)
	if c.Inbox.IdleInterval == 0 {
		c.Inbox.IdleInterval = 30 * time.Minute
	}
	c.Inbox.ProjectRoot = expandHome(c.Inbox.ProjectRoot)
	if c.Agent.PollInterval == 0 {
		c.Agent.PollInterval = 60 * time.Second
	}
	if c.Agent.ReconcileInterval == 0 {
		c.Agent.ReconcileInterval = 10 * time.Minute
	}
	if c.Agent.Timeout == 0 {
		c.Agent.Timeout = 45 * time.Minute
	}
	if c.Agent.MaxParallel == 0 {
		c.Agent.MaxParallel = 1
	}
	if c.Agent.MaxTurns == 0 {
		c.Agent.MaxTurns = 80
	}
	if c.Agent.LimitWait == 0 {
		c.Agent.LimitWait = 30 * time.Minute
	}
	set(&c.Relay.WebhookListen, "127.0.0.1:8781")
	set(&c.Relay.SSEListen, "127.0.0.1:8782")
	set(&c.Relay.WebhookURL, "http://"+c.Relay.WebhookListen)
	c.Relay.WebhookURL = strings.TrimRight(c.Relay.WebhookURL, "/")
	c.Agent.Browser = expandHome(c.Agent.Browser)
	for i := range c.Projects {
		set(&c.Projects[i].BaseBranch, "main")
		if k := c.Projects[i].MergeObserveKey; k != nil {
			c.Projects[i].MergeObserve = *k
		} else {
			c.Projects[i].MergeObserve = c.Projects[i].Reviewed()
		}
		c.Projects[i].Path = expandHome(c.Projects[i].Path)
		if strings.HasPrefix(c.Projects[i].Icon, "~/") {
			c.Projects[i].Icon = expandHome(c.Projects[i].Icon)
		}
	}
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(p, "~"))
	}
	return p
}

// Warnings are what the configuration sets to no effect. They do not stop the agent; switchboard doctor shows them.
func (c *Config) Warnings() []string {
	var w []string
	if auth := c.Claude.Auth; c.Quota.Set() && auth != "api_key" {
		if auth == "" {
			auth = "subscription"
		}
		w = append(w, fmt.Sprintf("quota is set but claude.auth is %s: the quota counts only the runs that use an API key, so it is not used", auth))
	}
	return w
}

func (c *Config) validate() error {
	var errs []error
	need := func(v, key string) {
		if strings.TrimSpace(v) == "" {
			errs = append(errs, fmt.Errorf("%s is required", key))
		}
	}
	if c.Version != 1 {
		errs = append(errs, fmt.Errorf("version must be 1, got %d", c.Version))
	}
	need(c.Host.Name, "host.name")
	if c.Inbox.RefreshInterval < MinRefreshInterval {
		errs = append(errs, fmt.Errorf("inbox.refresh_interval must be at least %v, got %v", MinRefreshInterval, c.Inbox.RefreshInterval))
	}
	if m := c.Inbox.ReadMode; m != ReadAdaptive && m != ReadAlways {
		errs = append(errs, fmt.Errorf("inbox.read_mode must be %s or %s, got %q", ReadAdaptive, ReadAlways, m))
	}
	if c.Inbox.IdleInterval < c.Inbox.RefreshInterval {
		errs = append(errs, fmt.Errorf("inbox.idle_interval must not be shorter than inbox.refresh_interval (%v), got %v", c.Inbox.RefreshInterval, c.Inbox.IdleInterval))
	}
	if n := c.Inbox.MergeGate.MaxPerDay; n != nil && *n < 1 {
		errs = append(errs, fmt.Errorf("inbox.merge_gate.max_per_day must be at least 1, got %d", *n))
	}
	if r := c.Inbox.ProjectRoot; r != "" && !filepath.IsAbs(r) {
		errs = append(errs, fmt.Errorf("inbox.project_root must be an absolute path or start with ~/, got %q", r))
	}
	if w := c.Plan.ApproveWord; strings.TrimSpace(w) == "" || strings.ContainsAny(w, " \t\r\n") {
		errs = append(errs, fmt.Errorf("plan.approve_word must be one word without spaces, got %q", w))
	}
	switch c.Comments.Language {
	case "en", "ja":
	default:
		errs = append(errs, fmt.Errorf("comments.language must be en or ja, got %q", c.Comments.Language))
	}
	switch c.Claude.Auth {
	case "subscription", "api_key":
	default:
		errs = append(errs, fmt.Errorf("claude.auth must be subscription or api_key, got %q", c.Claude.Auth))
	}
	if c.Agent.MaxParallel < 1 || c.Agent.MaxTurns < 1 || c.Agent.PollInterval < time.Second || c.Agent.Timeout < time.Minute {
		errs = append(errs, errors.New("agent: max_parallel and max_turns must be at least 1, poll_interval at least 1s, timeout at least 1m"))
	}
	if n := c.Agent.MaxFixAttempts; n != nil && *n < 0 {
		errs = append(errs, fmt.Errorf("agent.max_fix_attempts must be at least 0, got %d", *n))
	}
	if d := c.Agent.RetentionSet; d != nil && *d < 0 {
		errs = append(errs, fmt.Errorf("agent.retention must not be negative, got %v", *d))
	}
	if d := c.Agent.ResumeWithinSet; d != nil && *d < 0 {
		errs = append(errs, fmt.Errorf("agent.resume_within must not be negative, got %v", *d))
	}
	if c.Agent.LimitWait < 0 {
		errs = append(errs, fmt.Errorf("agent.limit_wait must not be negative, got %v", c.Agent.LimitWait))
	}
	for _, q := range []struct {
		key string
		v   *float64
	}{{"quota.daily_usd", c.Quota.DailyUSD}, {"quota.monthly_usd", c.Quota.MonthlyUSD}} {
		if q.v != nil && *q.v < 0 {
			errs = append(errs, fmt.Errorf("%s must not be negative, got %v", q.key, *q.v))
		}
	}
	errs = append(errs, checkAllowTools("agent.allow_tools_extra", c.Agent.AllowToolsExtra)...)
	if b := c.Agent.Browser; b != "" {
		if fi, err := os.Stat(b); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			errs = append(errs, fmt.Errorf("agent.browser must be an executable file, got %q", b))
		}
	}
	for _, f := range []struct{ key, effort string }{
		{"agent.effort", c.Agent.Effort}, {"agent.plan.effort", c.Agent.Plan.Effort}, {"agent.fix.effort", c.Agent.Fix.Effort},
		{"agent.review.effort", c.Agent.Review.Effort},
	} {
		if key, e := f.key, f.effort; e != "" && !slices.Contains(claudecode.Efforts, e) {
			errs = append(errs, fmt.Errorf("%s must be one of %s, got %q", key, strings.Join(claudecode.Efforts, ", "), e))
		}
	}
	if n := c.Labels; slices.Contains([]string{n.Ready, n.Plan, n.Go, n.Running, n.Waiting, n.Done}, n.Check) {
		errs = append(errs, fmt.Errorf("labels.check must differ from the state labels, got %q", n.Check))
	}
	if len(c.Projects) == 0 {
		errs = append(errs, errors.New("projects needs at least one project"))
	}
	for i := range c.Projects {
		p := &c.Projects[i]
		key := fmt.Sprintf("projects[%d]", i)
		need(p.Ref, key+".ref")
		need(p.Path, key+".path")
		need(p.Host, key+".host")
		if p.Ref == "" {
			continue
		}
		if err := p.parseRef(); err != nil {
			errs = append(errs, fmt.Errorf("%s.ref: %w", key, err))
		}
		errs = append(errs, checkAllowTools(key+".allow_tools_extra", p.AllowToolsExtra)...)
		if p.MaxParallel != nil && *p.MaxParallel < 1 {
			errs = append(errs, fmt.Errorf("%s.max_parallel must be at least 1, got %d", key, *p.MaxParallel))
		}
		errs = append(errs, checkChecks(key, p.Checks)...)
		if _, err := iconKind(p.Icon); err != nil {
			errs = append(errs, fmt.Errorf("%s.icon %w, got %q", key, err, p.Icon))
		}
		if (p.TokenRef == "") != (p.AgentIdentity == "") {
			errs = append(errs, fmt.Errorf("%s: token_ref and agent_identity override the agent together; set both or neither", key))
		}
	}
	if r := c.Agent.Relay; r != nil {
		need(r.URL, "agent.relay.url")
		need(r.TokenRef, "agent.relay.token_ref")
		if c.Agent.ReconcileInterval < c.Agent.PollInterval {
			errs = append(errs, errors.New("agent.reconcile_interval must not be shorter than poll_interval"))
		}
	}
	if r := c.Inbox.Relay; r != nil {
		need(r.URL, "inbox.relay.url")
		need(r.TokenRef, "inbox.relay.token_ref")
	}
	if a := c.Inbox.Auth; a != nil {
		if c.Forges.GitLab.TokenRef == "" && c.Forges.GitLab.InboxTokenRef == "" {
			errs = append(errs, errors.New("inbox.auth needs forges.gitlab: people log in with GitLab"))
		}
		need(a.ClientID, "inbox.auth.client_id")
		need(a.ClientSecretRef, "inbox.auth.client_secret_ref")
		if len(a.MemberGroups) == 0 && len(a.AdminGroups) == 0 && strings.TrimSpace(a.Owner) == "" {
			errs = append(errs, errors.New("inbox.auth needs member_groups, admin_groups or owner: nobody could log in"))
		}
		if !a.OwnerOnly() {
			errs = append(errs, c.checkBotAgents()...)
		}
	}
	errs = append(errs, c.validateRelay()...)
	errs = append(errs, c.validateNotify()...)
	// A forge's settings are required once a project is on it.
	if c.Uses("gh") {
		need(c.Forges.GitHub.TokenRef, "forges.github.token_ref (a project is on GitHub)")
		need(c.Forges.GitHub.AgentIdentity, "forges.github.agent_identity")
		if len(c.TrustedAuthors.GitHub) == 0 {
			errs = append(errs, errors.New("trusted_authors.github needs at least one login"))
		}
	}
	if c.Uses("gl") {
		need(c.Forges.GitLab.TokenRef, "forges.gitlab.token_ref (a project is on GitLab)")
		need(c.Forges.GitLab.AgentIdentity, "forges.gitlab.agent_identity")
		if len(c.TrustedAuthors.GitLab) == 0 {
			errs = append(errs, errors.New("trusted_authors.gitlab needs at least one login"))
		}
	}
	if err := secret.CredentialNameClash(c.SecretRefs()); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// SecretRefs lists every reference of a token or a secret the configuration names: the forges' tokens, the
// projects' overrides, the relays' bearer tokens, the webhook secrets, the notifiers' keys and the inbox's OIDC
// client secret.
func (c *Config) SecretRefs() []string {
	refs := []string{c.Forges.GitHub.TokenRef, c.Forges.GitHub.InboxTokenRef, c.Forges.GitLab.TokenRef, c.Forges.GitLab.InboxTokenRef}
	for _, p := range c.Projects {
		refs = append(refs, p.TokenRef)
	}
	if r := c.Agent.Relay; r != nil {
		refs = append(refs, r.TokenRef)
	}
	if r := c.Inbox.Relay; r != nil {
		refs = append(refs, r.TokenRef)
	}
	for _, h := range c.Relay.Hooks {
		refs = append(refs, h.SecretRef)
	}
	if t := c.Notify.Telegram; t != nil {
		refs = append(refs, t.TokenRef)
	}
	if f := c.Inbox.Notify.FCM; f != nil {
		refs = append(refs, f.CredentialsRef)
	}
	if a := c.Inbox.Auth; a != nil {
		refs = append(refs, a.ClientSecretRef)
	}
	return refs
}

// checkBotAgents refuses, with inbox.auth open to a group, an agent that posts as someone in trusted_authors: with
// several people on the inbox, a person's reply and the agent's post must be told apart on the forge (issue #146).
// An inbox only its owner can log in to is one person's, as without a login, and is not checked (ADR-084).
func (c *Config) checkBotAgents() []error {
	var errs []error
	trusted := map[string][]string{"gh": c.TrustedAuthors.GitHub, "gl": c.TrustedAuthors.GitLab}
	check := func(key, kind, login string) {
		if login != "" && slices.Contains(trusted[kind], login) {
			errs = append(errs, fmt.Errorf("%s %s is in trusted_authors: with inbox.auth open to groups, the agent needs a bot of its own (a bot account or a project access token)", key, login))
		}
	}
	if c.Uses("gh") {
		check("forges.github.agent_identity", "gh", c.Forges.GitHub.AgentIdentity)
	}
	if c.Uses("gl") {
		check("forges.gitlab.agent_identity", "gl", c.Forges.GitLab.AgentIdentity)
	}
	for i, p := range c.Projects {
		check(fmt.Sprintf("projects[%d].agent_identity", i), p.Forge, p.AgentIdentity)
	}
	return errs
}

var (
	repoRef    = regexp.MustCompile(`^gh:([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)$`)
	projectRef = regexp.MustCompile(`^gl:((?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)$`)
)

// ParseRef reads a project reference, gh:owner/repo or gl:group/project, into a Project with Ref, Forge, Owner and
// Repo set.
func ParseRef(ref string) (Project, error) {
	p := Project{Ref: ref}
	err := p.parseRef()
	return p, err
}

func (p *Project) parseRef() error {
	if strings.HasPrefix(p.Ref, "gl:") {
		m := projectRef.FindStringSubmatch(p.Ref)
		if m == nil {
			return fmt.Errorf("%q is not of the form gl:group/project or gl:group/sub/project", p.Ref)
		}
		p.Forge, p.Owner, p.Repo = "gl", m[1], m[2]
		return nil
	}
	m := repoRef.FindStringSubmatch(p.Ref)
	if m == nil {
		return fmt.Errorf("%q is not of the form gh:owner/repo or gl:group/project", p.Ref)
	}
	p.Forge, p.Owner, p.Repo = "gh", m[1], m[2]
	return nil
}

// Uses reports whether a configured project is on the forge ("gh" or "gl").
func (c *Config) Uses(forge string) bool {
	for _, p := range c.Projects {
		if p.Forge == forge {
			return true
		}
	}
	return false
}

// AgentTokenRef is the token the agent uses for p: the project's override, else its forge's token_ref.
func (c *Config) AgentTokenRef(p Project) string {
	if p.TokenRef != "" {
		return p.TokenRef
	}
	if p.Forge == "gl" {
		return c.Forges.GitLab.TokenRef
	}
	return c.Forges.GitHub.TokenRef
}

// AgentIdentity is the login the agent posts as on p: the project's override, else its forge's agent_identity.
func (c *Config) AgentIdentity(p Project) string {
	if p.AgentIdentity != "" {
		return p.AgentIdentity
	}
	if p.Forge == "gl" {
		return c.Forges.GitLab.AgentIdentity
	}
	return c.Forges.GitHub.AgentIdentity
}

// InboxTokenRef is the forge's inbox token, which no project overrides.
func (c *Config) InboxTokenRef(forge string) string {
	if forge == "gl" {
		return c.Forges.GitLab.InboxTokenRef
	}
	return c.Forges.GitHub.InboxTokenRef
}

// TrustedAuthorsOf lists the trusted logins of the forge.
func (c *Config) TrustedAuthorsOf(forge string) []string {
	if forge == "gl" {
		return c.TrustedAuthors.GitLab
	}
	return c.TrustedAuthors.GitHub
}

// ProjectsFor returns the projects assigned to host.
func (c *Config) ProjectsFor(host string) []Project {
	var out []Project
	for _, p := range c.Projects {
		if p.Host == host {
			out = append(out, p)
		}
	}
	return out
}

// deniedCommands are the commands every run refuses; an extra allow rule may not name them.
var deniedCommands = [][]string{{"git", "push"}, {"git", "rebase"}, {"gh"}}

// checkAllowTools refuses the extra allow rules under key that CheckAllowRule refuses.
func checkAllowTools(key string, rules []string) []error {
	var errs []error
	for _, r := range rules {
		if bad := CheckAllowRule(r); bad != "" {
			errs = append(errs, fmt.Errorf("%s: %q %s", key, r, bad))
		}
	}
	return errs
}

// CheckAllowRule tells why an extra allow rule may not be used, or "" when it may: it is blank, allows every
// command, or names what every run refuses. A broader rule such as Bash(git *) passes: the deny rules of the run
// still take precedence over it.
func CheckAllowRule(r string) string {
	rule := strings.TrimSpace(r)
	switch {
	case rule == "":
		return "is blank"
	case strings.HasPrefix(rule, "WebFetch"):
		return "allows WebFetch, which every run refuses"
	case rule == "Bash":
		return "allows every command"
	case strings.HasPrefix(rule, "Bash(") && strings.HasSuffix(rule, ")"):
		words := RuleWords(rule)
		if len(words) == 0 {
			return "allows every command"
		}
		for _, d := range deniedCommands {
			if len(words) >= len(d) && slices.Equal(words[:len(d)], d) {
				return fmt.Sprintf("allows %s, which every run refuses", strings.Join(d, " "))
			}
		}
	}
	return ""
}

// RuleWords returns the words of the command a Bash rule names, without its trailing wildcard: git and ls-tree for
// "Bash(git ls-tree *)". It is nil for a rule that is no Bash(...) rule, or names no command.
func RuleWords(rule string) []string {
	rule = strings.TrimSpace(rule)
	if !strings.HasPrefix(rule, "Bash(") || !strings.HasSuffix(rule, ")") {
		return nil
	}
	cmd := strings.TrimSuffix(strings.TrimPrefix(rule, "Bash("), ")")
	for _, suffix := range []string{":*", " *", "*"} {
		cmd = strings.TrimSuffix(cmd, suffix)
	}
	return strings.Fields(cmd)
}
