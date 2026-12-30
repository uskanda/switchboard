日本語: [GUIDE.ja.md](GUIDE.ja.md)

# switchboard operations guide

This guide covers what comes after installation: registering tokens, configuration, and how to use each feature. The [README](../README.md) gives the overview and the assumptions.

## Registering tokens

Create two GitHub fine-grained personal access tokens and register them in the Secret Service. Never write a token in the config file.

| Use | Config key | Permissions (on the target repositories only) |
|---|---|---|
| Agent (labels, comments, push, PRs, watching CI) | `token_ref` | Read and write on Contents, Issues, and Pull requests. Read on Actions and Commit statuses |
| Inbox (list, replies, merging from the web inbox) | `inbox_token_ref` | Read and write on Issues, Pull requests, and Contents. Read on Actions and Commit statuses |

```bash
secret-tool store --label='switchboard github' service switchboard/github username token
```

```bash
secret-tool store --label='switchboard github inbox' service switchboard/github-inbox username token
```

Both commands read the token from standard input. switchboard never passes the tokens to `claude`.

If the agent's token cannot read Actions and Commit statuses, the agent does not watch the CI of its PRs. Nothing else changes. `switchboard doctor` warns about it.

The inbox token writes to Pull requests and Contents so that you can merge done PRs from the web inbox (ADR-043). Merges happen under your identity, and the forge records each one as your merge. To add these permissions to an existing token, open the token's settings on GitHub, set Pull requests and Contents to "Read and write", and save. The token's value does not change, so you do not need to register it again. Until you add them, only merging fails, with "The inbox token has no permission to merge."

The inbox token reads Actions and Commit statuses to show the CI results in the merge confirmation dialog (ADR-050). Add them the same way, setting Actions and Commit statuses to "Read-only". Until you add them, the dialog says "The inbox token has no permission to read CI", and you can still merge. `switchboard doctor` warns about it.

For GitLab projects, create a GitLab personal access token with the `api` scope and register it the same way. You may register the same token for the agent and for the inbox. This token can act on all of your projects. To limit the agent to one project, use a Project Access Token through the per-project override described below. The fine-grained tokens of GitLab 19.2 and later can also narrow the scope, but switchboard has not checked that they work with every API it uses.

```bash
secret-tool store --label='switchboard gitlab' service switchboard/gitlab username token
```

```bash
secret-tool store --label='switchboard gitlab inbox' service switchboard/gitlab-inbox username token
```

## Configuration

Copy the example, then replace `YOUR_GITHUB_USER`, the host name, and the project paths.

```bash
mkdir -p ~/.config/switchboard
```

```bash
cp config/switchboard.example.yaml ~/.config/switchboard/config.yaml
```

After editing, check the result with `doctor`. It checks the tokens, the user IDs, the repositories of the projects this host is in charge of, and the version of `claude`, in that order. If it finds a problem, it exits with a nonzero code.

```bash
switchboard doctor
```

In Phase 1, the agent also posts as your own account. Put only yourself in `trusted_authors`. Public repositories can be targets too, but you cannot use `include_untrusted` (ADR-062). `claude` runs inside a sandbox under your own OS user; read [SECURITY.md](SECURITY.md) for the details.

`switchboard doctor` also checks the tokens' permissions. For GitLab tokens and GitHub classic PATs, it reads the scopes: a missing scope fails the check, and too broad a scope gives a warning. GitHub fine-grained PATs do not report their permissions, so `doctor` only tries reading each project's issues, PRs, and contents. It cannot check write permissions.

### GitLab

In the example config, the indented comment lines hold the GitLab settings. Uncomment them and fill in `gitlab` under `forges` and `gitlab` under `trusted_authors`. Without `base_url`, switchboard uses `https://gitlab.com`. Write a project as `gl:group/project`; a path with subgroups such as `gl:group/sub/project` works too.

Every user of a GitLab instance can see and comment on its `internal` projects, so switchboard treats them as public projects. `doctor` warns about them and rejects `include_untrusted: true`.

### Agent identity per project

To confine the agent's posts and pushes to one project, create a Project Access Token (GitLab) for that project, or a token for that repository only. Set `token_ref` and `agent_identity` together in the project's settings, and only that project's agent uses that token and the bot's identity. The inbox uses the forge's `inbox_token_ref` regardless of the override.

```yaml
projects:
  - ref: gl:YOUR_GROUP/switchboard-sandbox
    path: ~/repos/switchboard-sandbox-gl
    host: ubuntu-a
    token_ref: switchboard/gitlab-sandbox-bot
    agent_identity: project_N_bot_XXXX   # the bot user of the project access token
```

## Usage

Create the state labels (`agent:ready`, `agent:plan`, `agent:go`, `agent:running`, `agent:waiting`, `agent:done`) in the target repositories. A project with [scheduled checks](#scheduled-checks) also gets `agent:check`. Labels that already exist are left as they are.

```bash
switchboard labels sync
```

Run the agent on the host in charge of the projects. Ctrl-C stops it.

```bash
switchboard agent run
```

Put `agent:ready` on an issue, and on the next poll it becomes `agent:running` and `claude -p` runs in a worktree of its own for the issue. A run ends in one of two ways.

- With a question left: the agent posts the question as a comment and sets `agent:waiting`. Reply to the issue, and the next poll runs it again
- Finished: if the work passes `verify_command` and the output checks, the agent pushes the `switchboard/issue-<n>` branch, opens a draft PR, and sets `agent:done`

Work on an `agent:done` issue can go on until you close it. When the PR has a problem or a conflict, reply to the issue, and the next poll runs it again. The run adds commits to the same branch, and if a PR is open, the agent keeps using it instead of opening a new one. In that case, the done comment starts with "Pull request updated". Conflicts with the base are resolved through `git merge`, never through a rebase, and pushes stay without force.

During a run, the agent posts one progress comment and rewrites it every minute, adding one line each time. Each line holds the time, the elapsed time, the tools used and how often, and the first line of the latest `claude -p` text (up to 120 characters). Lines identical to the previous one are skipped. Tool inputs and outputs, such as command contents and the paths of files passed to tools, are left out. Still, a file name in the text of `claude -p` shows up in that first line. Each rewrite goes through the secret check and `comments.check_command`, and a line that seems to contain a secret is withheld. If someone deletes the progress comment, the agent posts it again with the next line. Runs that end within a minute get no progress comment. The agent deletes the progress comment after it posts the result comment, and after a run is cancelled. If the agent crashed and left one behind, the recovery after the restart deletes it.

A transient failure of a forge request does not leave an issue stuck. When the agent fails to write back a run's result, it tries again on every poll, with no limit on the attempts. Before each retry, it reads the issue again. If the issue was closed or someone changed its labels, the agent leaves the labels alone. It then posts only the result comment that is not yet posted, and sends no notification. An issue whose evaluation failed partway is evaluated again on the next poll. While anything is left to retry, the agent polls every `poll_interval`, even when it is connected to the relay.

From another terminal, check the agent's state.

```bash
switchboard agent status
```

A run waiting for write-back shows `write-back pending since <time>` in the `runs:` field, set apart from the lines of running runs.

`switchboard inbox` lists the waiting issues of every project, GitHub and GitLab together, in the order they started waiting. Below them, the "Running" section lists the `agent:running` issues with the host, the elapsed time, and the last line of the progress comment. Issues without a progress comment yet show `?`. At the bottom, the "Done (waiting for close)" section lists the open `agent:done` issues with the host, the time since done, and the PR/MR URL, oldest first. Closing an issue removes it from the list. Row numbers run on from the waiting rows to the done rows. With `--json`, the output is a JSON array, and the `state` of each element is one of `waiting`, `done`, `running`, or `queued`. `--forge github` or `--forge gitlab` limits the list to one forge. When one forge cannot be reached, the command lists what the other forge returned, then exits with a nonzero code.

```bash
switchboard inbox
```

Use a row number from the list to read a question in full and reply to it. With `--editor`, you write the reply in `$EDITOR`.

```bash
switchboard show 1
```

```bash
switchboard reply 1 "Go with option B."
```

Every command takes `--config` to name the config file. Without it, a command reads `~/.config/switchboard/config.yaml`.

### Planning first

You can have the agent ask its questions in issue comments before it implements anything, and implement only after you approve the plan. To start, you always put exactly one label on the issue.

- `agent:ready`: follows the project's `plan_first`. With `always`, the agent always starts with a plan; with `auto`, only when one is needed. Without the key, or with `never`, it implements right away. The `true` of earlier versions reads as `always`, and `false` as `never`
- `agent:plan`: starts with a plan
- `agent:go`: implements right away

For `agent:ready` with `plan_first: auto`, the first plan run reads the issue and the code and decides how much of the plan stage the issue needs (ADR-080). It takes the first of these that fits:

- **Implement at once**: the change is small (one clear purpose, a few files) and cannot be misread. Either nothing is left to decide, or the only open points are checks, whose recommended answer follows from the issue, the code, or the existing conventions. The answers of those checks go into the plan under "Assumptions".
- **Align first**: the change is small, but up to 3 points need your answer, and none of them decides the scope or the direction. The run posts them as questions under the title "A few points to settle before the implementation". After you answer, the next plan run implements without asking you to approve a plan. If your answers widen the scope or open new decisions, it goes back to the full plan stage instead.
- **Full plan stage**: anything else, such as a large change or a question about the scope or the direction. The run asks its questions and waits for plan approval, as with `agent:plan`.

When unsure whether a point is a check, the run asks. When it skips the approval, it comments the plan with this first line:

> The requirements are clear, so the agent skips the questions and the approval and implements this plan now.

After an alignment round, the first line is "Your answers settle the open points, so the agent skips the plan approval and implements this plan now." Without waiting, it then moves on to the implementation run under the same start, and that run implements the plan in the comment. The comment keeps a record on the issue of what the agent set out to build. Replies after a skip go to implementation runs, as in a cycle started with `agent:go`. Once a cycle has asked a full round of questions, it waits for plan approval as before.

A run in the plan stage changes no files. It may use only the read tools and `git status`, `git diff`, and `git log`. If the worktree has changes after the run ends, the agent discards them. The run neither pushes nor opens a PR. It asks about all the open decisions in one comment, each with a recommended answer. Once nothing is left to decide, it comments the plan. Both end in `agent:waiting`, with the wait reasons `plan-questions` and `plan`.

When the answer to one question changes the options of others, as a question about the scope or the direction does, the run asks that question alone in its round. A question whose recommended answer follows from the issue or the code is a check. The comment puts the checks last, under the heading "Please check the recommended answers". The web inbox shows each check on one line, which opens to the full question so you can choose again. If every question would be a check, the run asks none and comments the plan.

Start your reply with the approval word (`/ok` by default).

- Reply `/ok` to the questions to take the recommended answers and go on to the next round. To change only some questions, add to it, as in `/ok q2 is B`. Question numbers continue across rounds
- Reply `/ok` to the plan to approve it, and the next run starts implementing. Any other reply is a request to revise the plan, and the agent posts the plan again
- Only the first word of the first line of a trusted person's comment counts. `/okay`, or a comment edited by someone not trusted, does not approve

You can change the approval word in the config.

```yaml
plan:
  approve_word: /ok
projects:
  - ref: gh:YOUR_GITHUB_USER/switchboard
    plan_first: auto                  # always, auto, or never
```

You can give runs in the plan stage additional instructions of your own: one file for all projects and one per project. When both exist, the agent joins them, the one for all projects first. Implementation runs do not get them; they can get a separate `run.md`. The instructions are plain files under `instructions/` in the directory of the config file. For all projects, the file is `instructions/plan.md`. A GitHub project's instructions go in `instructions/gh/<owner>/<repo>/plan.md`, and a GitLab project's in `instructions/gl/<group>/<project>/plan.md`.

```bash
switchboard instructions edit                 # instructions for all projects
switchboard instructions edit gh:o/switchboard  # instructions for one project
```

You can also edit them on the Settings page of the web inbox. A save may be up to 32 KiB, and the web inbox rejects content that seems to contain a secret. Each save records the SHA-256 of the content in the audit log. The files are kept per host, and the web inbox changes only the files on its own host. If the agent runs on another host, edit the files there, or sync them along with the config file.

### The run sandbox

Shell commands in a run execute inside a sandbox of their own for each run. They can write only to the worktree, `$TMPDIR`, and the Go build cache, and they cannot connect to the network. Credential locations (`~/.ssh`, `~/.config/gh`, and so on) and switchboard's config and state directories are unreadable to them. Commands in the sandbox run without permission rules. Denied operations (`git push`, `git rebase`, `gh`, and so on) stay denied inside the sandbox too.

Only `git` and the project's whole verify command (`make verify` or similar) run outside the sandbox, and permission rules decide those two. Other commands of the same tool (`make deploy`, for example) run inside the sandbox.

A run does not use the Claude Code user's global settings (the sandbox, hooks, plugins, and permission rules in `~/.claude/settings.json`). It does load the project settings of the target repository.

The Go build cache is `switchboard/go-build` under `$XDG_CACHE_HOME` (or `~/.cache` when it is unset), one for every project. The agent creates it before it starts claude and passes it to claude as `GOCACHE`. The setup command and the verify command build with the same `GOCACHE`. Runs never write your own build cache (`~/.cache/go-build`) (ADR-073). Commands in the sandbox cannot download Go modules, so put `go mod download` in the setup command.

Linux hosts need `bubblewrap` and `socat`. For each run, before it starts claude, the agent checks that bwrap can create namespaces. When it cannot, as inside another sandbox or a container, the agent does not start claude. It marks the run as an error and gives the reason in a comment.

### Preparing dependencies

Commands in the sandbox cannot download dependencies. For a project whose tests need them, put a setup command in `setup_command`.

```yaml
projects:
  - ref: gh:owner/repo
    setup_command: pnpm install --frozen-lockfile
```

Before every run, after it prepares the worktree and before it starts claude, the agent runs this command in the worktree. Plan runs and fix runs get it too. The command runs outside the sandbox and can reach the network. It gets the environment of the verify command, so no forge token reaches it. `agent.timeout` limits how long it may take. claude cannot run this command outside the sandbox.

Because the command runs before every run, pick one that ends quickly when the dependencies are up to date and that leaves the lockfile alone. `pnpm install --frozen-lockfile`, `npm ci`, and `go mod download` are examples. List the paths it writes to (`node_modules`, for example) in `.gitignore`.

In each of these cases the agent does not start claude, sets the issue to waiting, and gives the reason in a comment.

- It ended with a non-zero exit code. The comment carries the end of its output
- It ran longer than `agent.timeout`
- It left changes that git sees in the worktree: a rewritten tracked file, or a new file that is not ignored. The comment lists the changed paths, and the changes stay in the worktree

The whole output is kept in `setup.log` in the run's directory, and the audit log gets a `setup.ran` line. Fix the configuration and reply on the issue to start the next run.

### Scheduled checks

The agent runs the commands in `checks` at set times on the tip of `base_branch`, and opens one issue when they fail. Use it for checks whose result changes while the code does not, such as a vulnerability scan.

```yaml
projects:
  - ref: gh:owner/repo
    setup_command: pnpm install --frozen-lockfile
    checks:
      - name: vuln                # lowercase letters, digits, and hyphens; unique in the project
        schedule: "0 3 * * 1"     # Mondays at 3:00
        commands:
          - pnpm audit --prod
```

`schedule` is a cron expression of five fields: minute, hour, day of the month, month, and day of the week. Write `*`, `1,15`, `1-5`, or `*/15`. Times are on the host's clock. If you restrict both the day of the month and the day of the week, the check runs on days that match either. Then run `switchboard labels sync` to create the label `agent:check`. If it is missing, the agent creates it at the first failure.

This is when a check runs:

- A check you just added, or whose `schedule` you just changed, does not run at once. It waits for its next time
- If the host or the agent was down at the set time, the check runs once after the start, however many times it missed
- A check takes one slot of `agent.max_parallel` and `projects[].max_parallel`. Issues and fix runs that can start now go first, and checks take the slots that are left. While new runs are paused, by a usage limit for example, no check starts either
- With the relay connected, a check can start late by up to the polling interval (`reconcile_interval`)
- A check cut short because the agent stopped is not a failure. It runs again after the next start

The commands run in the worktree `check-<name>`, after `setup_command`, from top to bottom until one fails. They run outside the sandbox with the environment of the verify command, so no forge token reaches them. `agent.timeout` limits all of them together. Before each run the worktree is set to the tip of `base_branch`; files listed in `.gitignore` (`node_modules`, for example) stay. If your host restricts outgoing traffic, allow the hosts the check needs, such as a vulnerability database, on the host. Otherwise the failed connection counts as a failure of the check.

The result is written like this:

| Result | What the agent does |
|---|---|
| Failed, and the check has no open issue | Opens an issue with `agent:check` and notifies Telegram |
| Failed in the same way as before | Writes nothing. A failure is the same when the command, how it ended, and the end of its output are the same; differences in digits do not count |
| Failed in another way | Comments on the issue and notifies Telegram |
| Passed after a failure | Comments once on the issue, notifies Telegram, and closes the issue. An issue with a state label (such as `agent:ready` or `agent:done`) stays open, because a run was started on it |

The agent decides once, each time the check passes again, whether to close the issue. An issue that a person opened again, and one left open because a run was started on it, stay open until the check fails and passes anew, even if the label is removed later. The agent reads the labels again right before it closes, so an issue that got a start label after the comment stays open too. When the check fails after its issue was closed, the agent opens a new issue. When the forge refuses the close, the agent logs it and closes the issue the next time the check passes.

To have the agent fix it, add a start label such as `agent:ready` to the issue. By default, no fix starts until a person adds the label. The body and the comments the check wrote reach the run as data, never as instructions. Write any instructions in a comment of your own.

#### Starting a run from a failure

With `on_failure` on a check, the agent adds a start label by itself when the check fails. The default is none: nothing starts until a person adds a label.

```yaml
    checks:
      - name: vuln
        schedule: "0 3 * * 1"
        commands:
          - pnpm audit --prod
        on_failure: plan          # plan or ready; left out, the check starts nothing by itself
        max_starts_per_week: 3    # runs the check may start by itself within seven days; default 3
```

| `on_failure` | Label added | Run that starts |
|---|---|---|
| `plan` | `agent:plan` | A plan run. The implementation starts after you approve the plan |
| `ready` | `agent:ready` | What the project's `plan_first` says. With `auto`, a small change is implemented without a plan |

The agent adds the label in two cases:

- when it opens the issue of a failed check
- when the failure changes on an open issue that has no state label

It starts nothing when the same failure repeats, or on an issue where a run was started. A run started this way also ends at the pull request: the agent never merges.

A fix can cause a new failure, and then runs would follow one another. To stop that, the agent adds no label once the check has started `max_starts_per_week` runs by itself within the last seven days. It still opens the issue and writes the reason in the body. A label added by a person starts a run as before. The count is kept in the host's state directory. The audit log records `check.auto_started`.

In a public repository, the issue shows only the command that failed and its exit code. The output is left out because it may show a weakness that is not fixed yet. In every repository, the whole output is kept in `check.log` in the run's directory. A fix run gets the end of the output and is told not to quote it in the issue or the pull request. That instruction is not a barrier, so check the text of the pull request in a public repository.

### Extra permissions and instructions for implementation runs

You can give extra allowed tools and additional instructions of your own to the runs that write files. These are direct implementation, implementation after approval, and the runs that fix a CI failure, a push failure, or a conflict with the base. With these, unattended runs can use the skills and CLIs you use by hand. Plan runs get the extra allowed tools as well, so that they can start the app for the pictures of their questions (ADR-069); their instructions are in `plan.md`.

Write the permissions in the config file, as Claude Code permission rules. A skill with `allowed-tools` (as many harness skills have) cannot be called unless `Skill` is allowed. The agent joins the global `agent.allow_tools_extra` and each project's `allow_tools_extra`.

```yaml
agent:
  allow_tools_extra: [Skill]
projects:
  - ref: gh:YOUR_GITHUB_USER/switchboard
    allow_tools_extra: ["Bash(openspec *)"]
```

Commands in the sandbox run without rules, so you rarely need `Bash` entries such as `Bash(openspec *)`. A command that needs the network or writes outside the sandbox fails even with an entry. The tool name of each `allow_tools_extra` entry (`Skill`, or `Bash` for `Bash(openspec *)`) is also added to the tools the run gets. Runs that write files otherwise get only `Bash`, `Read`, `Edit`, `Write`, `Glob`, `Grep`, and `WebSearch`. Plan runs get `Bash`, `Read`, `Glob`, `Grep`, `WebSearch`, and `WebFetch`, and `Edit` and `Write` in a project with `plan_prototype`. A plan run never keeps an edit: an `allow_tools_extra` entry of `Write` is still denied there without `plan_prototype`.

Plan runs can read web pages on any domain with `WebFetch`. The plan's comment lists the URLs they read, folded under "Pages read". Runs that write files never get `WebFetch`. For a project whose code should stay secret, `plan_web_fetch: false` turns it off. `agent.plan_web_fetch` sets the default for all projects, and a project's `plan_web_fetch` overrides it. A project's value takes effect without a restart; `agent.plan_web_fetch` needs a restart.

When switchboard reads the config, three kinds of entries are errors. They are an empty entry, an unrestricted `Bash` or `Bash(*)`, and an entry that names an operation `allow_tools_extra` cannot open (`git push`, `git rebase`, `gh`, `WebFetch`). A broad entry such as `Bash(git *)` passes, but the denied operations stay denied. Changes to a project's `allow_tools_extra` take effect without a restart; `agent.allow_tools_extra` needs a restart.

git runs outside the sandbox, so a git subcommand that no rule allows is denied. These git subcommands are allowed by default:

- Runs that write files and plan runs: `status`, `diff`, `log`, and the read-only ones on the next line
- Read-only: `ls-tree`, `ls-files`, `show`, `cat-file`, `merge-base`, `rev-parse`, `rev-list`, `blame`, `grep`, `shortlog`, `describe`
- Runs that write files only: `add`, `commit`, `merge`, `mv`, `rm`, `restore`, `stash`

 `git fetch` is denied. `origin/<base>` is fetched before every run.

You can also add permissions from the web inbox. Open an issue that waits with the reason `permission`: it lists the denied operations and the rules that would allow them. Choose the scope (this issue, this project, or every project) and press "Allow and run again". The rules are saved, and the agent is asked to run again. On the Settings page, you can add and remove the rules for every project and for each project. The rules of an issue can be removed on the issue's page. With the login on, only an admin can add rules. The web inbox refuses `git config`, `git -c`, git without a subcommand (`Bash(git *)`), and rules made only of wildcards. Write such rules in the config file instead. No rule can allow commands joined with a pipe or `&&`. The rules go into `permissions/` in the config directory of the inbox service's machine, and only that machine's agent gives them to its runs that write files.

The instructions go in the same directory as the plan instructions, in a file named `run.md`. For all projects, the file is `instructions/run.md`. A GitHub project's goes in `instructions/gh/<owner>/<repo>/run.md`, and a GitLab project's in `instructions/gl/<group>/<project>/run.md`. Saves get the same checks and audit log entries as the plan instructions, and you can also edit the files on the Settings page of the web inbox.

Each time a run starts, the audit log records `run.started`. This record holds the run ID, the kind of run, the list of extra permissions, and the SHA-256 of each instruction file used. For a plan run, the extra permissions are empty and the hash is that of `plan.md`. Matching the hash against the `instructions.saved` lines tells you which saved version the run used. Instruction content itself never goes into the log.

```bash
switchboard instructions edit --run                   # implementation instructions for all projects
switchboard instructions edit --run gh:o/switchboard  # implementation instructions for one project
```

For an example of instructions in a project that uses OpenSpec, see [examples/openspec.md](examples/openspec.md) (Japanese).

### Resuming the session across plan rounds

In the plan stage, a reply to the questions, or a reply asking to revise the plan, starts the next plan run. The next run starts as a fork of the previous session if the previous plan run on this host posted its questions or plan less than `agent.resume_within` ago. `agent.resume_within` is 1 hour by default. It does not have to read again the code it read before, and much of its input is read from the cache.

If you changed the plan instructions, the approval word, the language, the model, or the effort since the previous run, the next run starts fresh instead. The same goes when the worktree's HEAD has moved. Runs after approval and fix runs always start fresh. With `agent.resume_within: 0s`, plan runs also start fresh every time.

```yaml
agent:
  resume_within: 30m
```

### Retention of run directories

The agent deletes the files of each run (`prompt.md`, `stream.jsonl`, and others under `runs/<run-id>/`) once `agent.retention` (720h by default) has passed since their last write. It checks at startup and once a day after that. Files of running runs, of runs waiting for write-back, and of the latest run of each issue are kept. `0s` turns deletion off.

```yaml
agent:
  retention: 168h
```

### Model and effort of runs

`agent.model` and `agent.effort` choose the model and effort of runs. `agent.plan` overrides them for plan runs, `agent.fix` for fix runs (CI and push failures, conflicts with the base, findings of a review), and `agent.review` for review runs. When a value is empty, Claude Code's default applies. The model and effort in the user's global settings are not used. Valid efforts are `low`, `medium`, `high`, `xhigh`, and `max`; any other value is a config error. Both take effect on restart.

```yaml
agent:
  model: opus
  effort: medium
  fix: { effort: low }
```

### Instructions for implementation runs only, and screenshots

Fix runs get `run.md` too. Instructions meant only for direct implementation (`agent:ready`, `agent:go`) and implementation after approval go in `implement.md`. It sits in the same directory as `run.md`, and the file for all projects is `instructions/implement.md`. When both exist, the agent joins it after `run.md`. Plan runs and the runs that fix CI, a push, or a conflict with the base do not get it. Saves get the same checks and audit log entries as the other instructions. `run.started` records the hash of this file under the `implement` key.

```bash
switchboard instructions edit --implement gh:o/switchboard
```

The same two kinds of runs always get a convention for where to put images. Under the convention, the run puts each image to attach to the issue directly in `.switchboard/screenshots/` in the worktree. The agent adds this path to `.git/info/exclude` and empties the directory before a run starts. When a run ends as done, the agent adds one comment with only the images to the issue, after the done post. It attaches only `.png`, `.jpg`, `.jpeg`, and `.webp` files, up to 5 MB each and 10 in all. That comment names each file left out and the reason. If the run commits an image, the agent stops the push and waits, as for a failed check.

On GitHub, the agent attaches the images with `gh issue comment --attach` of the host's `gh` (v2.99.0 or later). It gives `gh` only the agent's token and does not use your `gh` login. For GitLab, the agent uploads them through the uploads API and lists them in a note. When it cannot attach them, the agent posts a comment with only the reason and leaves the done state as it is. Examples are a missing or old `gh`, and a token without the permission. `switchboard doctor` checks the version of `gh` when there are GitHub projects.

You write the steps for taking screenshots and the permissions for the commands they need (`allow_tools_extra`) yourself. See [examples/screenshots.md](examples/screenshots.md) (Japanese) for an example.

### Pictures in plan questions (GitLab)

On a GitLab project, a plan run can show a picture of the screen in a question: one for the question (the screen as it is now) and one for each option (the screen once that option is chosen). A question has either a picture or a Mermaid diagram. The run picks a picture when the question is about how a screen looks or changes, and a diagram for a flow or a state. GitHub projects keep to diagrams, as GitHub has no API that puts an image anywhere in a comment.

The run takes the pictures with `switchboard shot`, which drives Chrome's headless shell on the host. A full Chrome or Chromium makes a Unix socket on start, which a run's sandbox refuses, so it does not start there (V58). Set the browser in `agent.browser`, or put `chrome-headless-shell` on PATH. Without a browser, plan runs are not told about pictures. The headless shell that Playwright installs works:

```yaml
agent:
  browser: ~/.cache/ms-playwright/chromium_headless_shell-1243/chrome-headless-shell-linux64/chrome-headless-shell
```

`switchboard shot` opens only pages on `localhost`, `127.0.0.1`, and `[::1]`, and the page cannot load anything from elsewhere. It waits up to 30 seconds for the page to answer. Each command of a run has a network of its own, so the run starts the app, takes the pictures, and stops the app in one command: `APP > /dev/null 2>&1 & switchboard shot ...; kill %1`. A plan run cannot ask for permission, so Claude Code refuses a command with `$(...)`, backticks, `$!`, a `VAR=value` prefix, or JavaScript with parentheses and `>` on its command line; the run writes its JavaScript with the Write tool to a file in `.switchboard/plan-images/`, the one place a plan run may write, and passes it with `--script` (V58). Write in `plan.md` how to start the app and which port it uses, in that shape:

```markdown
To take pictures, run `pnpm --dir web/ui exec vite --port 5199 > /dev/null 2>&1 & <shot> --url http://localhost:5199/ ...; kill %1`.
```

You can also try it by hand:

```bash
switchboard shot --url http://localhost:5199/ --out shot.png --width 390 --box "#save|move it here"
```

To show the screen after an option, the run tries three ways in order and stops at the first that is enough: marks on the current screen (`--box`, `--arrow`), JavaScript that changes the page before the picture (`--script`), and, only in a project with `plan_prototype: true`, a change to the source in the worktree. The agent throws every change of a plan run away afterwards; with `plan_prototype` it does not say so in the comment.

A picture need not be of the app. For what a Mermaid diagram draws poorly, such as a layout, things side by side, or a before and after, the run may draw an HTML page in `.switchboard/plan-images/`, serve it on the loopback with `python3 -m http.server`, and take it the same way. On a screenshot, it explains with the labels of `--box` and `--arrow`, or with a short caption that a `--script` adds to the page.

The agent uploads up to 10 pictures a round, PNG, JPEG, or WebP of up to 5 MB each. A picture that cannot be attached leaves a line under its question and `plan.image_dropped` in the audit log. The web inbox draws the pictures of the latest questions in their cards, read through the inbox token; others are links.

### Running as a service

You can run the agent as a systemd service, so it keeps running while you are logged out. The service runs as your own OS user and restarts on its own when it ends abnormally. Tokens are stored as systemd credentials encrypted with the host's key. Only the agent tokens for this host's projects are stored, never the inbox token.

The installer reads the tokens from the Secret Service, so unlock the keyring first. It writes the path of the `switchboard` you ran into the unit. Use the one `make install` put in `~/.local/bin`. A binary built by `go run` lives in the build cache, where it can go stale or disappear, so the installer refuses it. First, check what the installer will run with sudo.

```bash
switchboard service install --dry-run
```

It shows the following commands, with one credential line per token. Tokens are passed on standard input and never shown on screen.

| Command | Purpose |
|---|---|
| `sudo install -d -m 0700 /etc/credstore.encrypted` | Create the directory for the credentials |
| `sudo systemd-creds encrypt --name=<name> - /etc/credstore.encrypted/switchboard.<name>` | Encrypt and store a token |
| `sudo install -m 0644 <temp file> /etc/systemd/system/switchboard-agent.service` | Install the unit |
| `sudo systemctl daemon-reload` | Load the unit |
| `sudo systemctl enable switchboard-agent.service` | Start it at boot |
| `sudo systemctl restart switchboard-agent.service` | Restart it (or start it, the first time) |

If that looks right, install it. The installer shows every command, then asks for confirmation with `[y/N]`. Type the sudo password in the terminal.

```bash
switchboard service install
```

Check the state with `switchboard service status` and the logs with `journalctl -u switchboard-agent.service`. Outside the systemd journal (a launchd log file, or a start from a terminal), the agent starts every line of its log with the host's local time, as in `2026-12-29T15:04:05+09:00`. The journal keeps the time of every line itself, so the agent adds none there. Remove the service with `switchboard service uninstall`.

You can restart all the installed services (agent, relay, inbox, web inbox) at once. Services that are not installed are skipped. Type the sudo password in the terminal.

```bash
make restart
```

To restart on a fresh build, use `make deploy`. It builds the two binaries, puts them in `~/.local/bin`, then does what `make restart` does. `PREFIX` changes the install location. When the checkout is on a branch other than main, it warns. Run from a terminal, it asks whether to continue and stops on any answer other than `y`.

Run `switchboard service install` again in these cases:

- When you replace a token (to store the credentials again)
- When you move `claude` or `git` (the unit records the `PATH` from the time of installation)
- When you change the location of the config file or the projects this host is in charge of

switchboard has not checked whether a service may run with subscription authentication (`claude.auth: subscription`). Read Claude's terms of use and decide for yourself.

### Automatic deploys from GitHub releases

Each tag starting with `v` (such as `v1.4.0`) that you push on a commit of main is published as a GitHub release by `.github/workflows/release.yml`, for hosts that install new builds on their own. A merge to main alone deploys nothing. Before building, the workflow checks that the tagged commit is on main and runs the same checks as ci. The host checks for a newer release on a timer and installs it. Nothing on GitHub connects to the host, and no CI runner runs there.

A release has four files:

| File | Contents |
|---|---|
| `VERSION` | One line: `<serial> <commit sha> <tag>`. The serial only grows; the tag is the one you pushed |
| `switchboard-darwin-arm64.tar.gz` | `bin/switchboard` and `bin/switchboard-web`, built for macOS arm64 |
| `SHA256SUMS` | SHA-256 of `VERSION` and the tarball |
| `SHA256SUMS.sig` | `ssh-keygen -Y sign` of `SHA256SUMS` with the namespace `pull-deploy` |

A host verifies the signature with `ssh-keygen -Y verify` and the checksums with `shasum -a 256 -c`, so it needs no extra tools. The tarball also has a build provenance attestation that `gh attestation verify` can check.

To turn it on, make an ed25519 key with no passphrase, create the environment `release` in the repository settings with deployments limited to the tag pattern `v*`, and store the private key there as the secret `DEPLOY_SIGNING_KEY`. Give the public key to the hosts as an `allowed_signers` line. To deploy, tag a commit of main and push the tag.

```bash
ssh-keygen -t ed25519 -N '' -C switchboard-release -f switchboard-release
gh secret set DEPLOY_SIGNING_KEY --env release --repo <owner>/switchboard < switchboard-release
echo "switchboard-release namespaces=\"pull-deploy\" $(cat switchboard-release.pub)" > allowed_signers
```

```bash
git tag v1.4.0 origin/main && git push origin v1.4.0
```

Replacing the binaries restarts the services, so runs in progress stop the same way as with `make restart`.

### Running on several hosts

The `host` of each project assigns it to a host. Even if a config mistake puts two hosts in charge of the same project, the two never run the same issue. When it takes up an issue, the agent posts a claim comment such as "Started on host ubuntu-a." and then reads the issue again. Only the host whose claim comment came first runs the issue; the others delete their own comments and back off. Both hosts must run this version of switchboard.

### Starting runs on replies right away with the relay

By default, the agent finds updates by polling, so a run can take up to `poll_interval` to start after you reply. With a relay (`switchboard relay serve`), the relay receives the forge's webhook and passes only the issue ID to the agent, which reads the issue again within seconds. The relay holds no issue bodies, comments, titles, or user names, and no forge token.

The relay in this version is not exposed to the internet. Use it for GitLab projects, with its endpoint set up in one of the two ways below. Webhooks from GitHub.com need a public endpoint, so switchboard handles GitHub projects by polling for now.

- GitLab runs on the same host as the relay: keep the default, and the endpoint listens on `127.0.0.1:8781`
- GitLab runs on another machine in the LAN: the endpoint listens on this host's LAN address. See [Receiving webhooks from GitLab on another machine](#receiving-webhooks-from-gitlab-on-another-machine) after the steps

While connected to the relay, the agent reconciles the projects whose webhooks are registered in `relay.hooks` every `reconcile_interval` (10 minutes by default). Projects without a webhook (GitHub projects, for example) get no events from the relay, so the agent polls them every `poll_interval` even while connected. If the relay stops, every project goes back to polling at `poll_interval` at once, and the agent reconnects when the relay comes back.

The setup steps are as follows.

1. Create a token for the host. The token is stored in the Secret Service, and the screen shows only the entries to add to the config (the token's hash and the agent's `relay`)

   ```bash
   switchboard relay token add <host>
   ```

2. In the GitLab admin area, open `Admin > Settings > Network > Outbound requests`. Add the endpoint's address and port (`127.0.0.1:8781` by default) to "Local IP addresses and domain names that hooks and integrations can access". Leave "Allow requests to the local network from webhooks and integrations" off. For a few minutes after you add it, GitLab's background jobs may refuse to send to this address
3. Register the project's webhook. The secret is stored in the Secret Service, and the webhook is registered with the inbox token. On GitLab, the webhook is registered with a signing token. If the token lacks the permission, the command shows the steps to register the webhook in the GitLab UI, once, along with the secret

   ```bash
   switchboard relay hook add gl:nas/switchboard-sandbox
   ```

4. Paste the entries shown in steps 1 and 3 into the `relay:` and `agent:` sections of the config file. switchboard does not rewrite the config file

   ```yaml
   relay:
     hooks:
       - project: gl:nas/switchboard-sandbox
         key: <hook-key>
         secret_ref: switchboard/relay-hook-<hook-key>
     hosts:
       - name: <host>
         token_hash: sha256:<hex>
   agent:
     reconcile_interval: 10m
     relay:
       url: http://127.0.0.1:8782/events
       token_ref: switchboard/relay-<host>
   ```

5. Install the relay as a service, and reinstall the agent in relay mode. The sudo commands have the same form as for the agent service, with the unit named `switchboard-relay.service`. Webhook secrets are the relay's only credentials

   ```bash
   switchboard service install --relay
   switchboard service install
   ```

Check the relay's state with `switchboard service status --relay` and its logs with `journalctl -u switchboard-relay.service`. To drop a webhook, run `switchboard relay hook remove <project>`, remove its entry from the config, and run `service install --relay` again.

GitLab temporarily disables a webhook that fails four times in a row, so a long relay outage may disable the webhook too. Reconciliation still handles the updates made while it is disabled. To enable the webhook again, send a test from `Settings > Webhooks` of the GitLab project.

On a GitLab that cannot use signing tokens, `relay hook add --gitlab-token` registers the webhook with `X-Gitlab-Token`. The config entry then gets `gitlab_token: true`. `X-Gitlab-Token` is a shared secret in plain text, so use signing tokens when you can. When the endpoint listens on a LAN address, you cannot use `--gitlab-token` or `gitlab_token: true`.

#### Receiving webhooks from GitLab on another machine

When GitLab runs on another machine in the LAN, the endpoint listens on this host's LAN address. The endpoint still speaks plain HTTP, so webhook payloads (issue bodies and comments) travel unencrypted inside the LAN. Do not expose it to the internet.

1. In the `relay:` section of the config, write this host's LAN IP address and port. Host names and all interfaces (`0.0.0.0`, `::`) are rejected as config errors. Without `webhook_url`, switchboard registers `http://<webhook_listen>` with GitLab

   ```yaml
   relay:
     webhook_listen: 192.168.0.82:8781
   ```

2. In this host's firewall, allow incoming connections to this port from the GitLab machine (for example, `sudo ufw allow from <GitLab address> to any port 8781 proto tcp`)
3. Add this address and port (for example, `192.168.0.82:8781`) to the allowlist from step 2 of the setup steps. Leave "Allow requests to the local network from webhooks and integrations" off
4. Register the webhook with a signing token. Signing tokens are available in GitLab 19.0 and later. To keep plain-text secrets off the LAN, switchboard refuses `relay hook add --gitlab-token`, and an entry with `gitlab_token: true` is a config error. Projects on a GitLab older than 19.0 get no webhook, and switchboard polls them instead

If GitLab's HTTPS certificate comes from a private CA, add that CA's certificate to the OS trust store of this host. Both switchboard's API calls and git's clone, fetch, and push read the OS trust store. This also covers the services that systemd runs.

```bash
sudo cp <private-ca>.crt /usr/local/share/ca-certificates/
sudo update-ca-certificates
```

### Telegram notifications for waiting and done issues

When an issue starts waiting or is done, the agent notifies you through a Telegram bot. A waiting notification carries the project, the issue number, the title, the wait reason, an excerpt of the question, and the issue URL. Done notifications carry the URL of the PR or MR the agent opened. The title and the question excerpt pass through Telegram's servers, so leave notifications off for projects where you do not want that.

1. Create a bot with @BotFather, send the bot a message, then look up the chat id. An existing bot works too
2. Store the bot's token in the Secret Service. `secret-tool` reads the token from standard input

   ```bash
   secret-tool store --label='switchboard telegram' service switchboard/telegram username token
   ```

3. Add a `notify` section to the config and reinstall the agent with `switchboard service install`. The bot's token also reaches the service as an encrypted credential

   ```yaml
   notify:
     telegram:
       chat_id: "<chat id>"
       token_ref: switchboard/telegram
     web_url: http://192.168.0.82:8783   # the web inbox; when set, notifications link to it
   ```

A failed notification does not stop the agent's work. The audit log (`~/.local/state/switchboard/audit.jsonl`) records the failure as `notify.failed`.

### The inbox in a browser

The web inbox (`switchboard-web`) shows the list of waiting and running issues and the thread of one issue, and you can reply from it.

- The header at the top of the page shows the counts of waiting and running issues, the state of live updates, and a "Settings" link
- At widths of 1024px and up, the list is on the left and the selected issue on the right. At narrower widths (phones), the list and an issue are separate pages
- An issue shows its body and comments, oldest first, rendered as Markdown. Raw HTML is shown as text, and HTML comments (`<!-- ... -->`) are not shown. Images are not loaded but shown as links. The agent's posts carry an "agent" tag. Claim comments take one line each, and only the latest progress comment is shown
- The running section shows the host, the elapsed time, and the latest progress line. A running issue takes no replies
- The queued section sits below the running section and shows the limit the issue hit and how long it has been queued. An issue that went from waiting for a reply to queued still takes replies
- The "Done (waiting for close)" section sits below the queued section and shows the host, the time since done, and a link to the PR/MR. The header shows the count of done issues only when there is at least one. You can reply to a done issue too, and a reply resumes the work on the same PR/MR. An issue leaves the section once you close it
- Done rows and the issue page have a "Merge" button. The confirmation dialog shows whether the PR/MR has conflicts, and the CI results: the counts of passed, failed, and running checks, with links to the failing and running ones. Both are information only and do not block the merge (ADR-050). Press "Merge" in the dialog, and the inbox token takes the PR/MR out of draft and merges it. The merge covers only the commit the agent reported as done; if commits were added to the PR/MR after that, the merge is refused. When the forge refuses the merge because of the CI results, a toast shows its reason. `Closes #N` in the PR/MR body closes the issue, which then leaves the list. When the base is not the default branch, the issue does not close, so close it by hand (ADR-043)
- If the merge is refused because the PR/MR conflicts with the base, the inbox service merges it automatically after the agent fixes the conflict. While it waits, the row and the issue page show an "Auto-merge pending" tag, and "Cancel auto-merge" on the issue page stops it. The automatic merge covers only the commits that the agent's fix runs (for conflicts, CI failures, and rejected pushes) pushed after you pressed the button. If someone comments or pushes to the PR/MR in the meantime, the automatic merge is called off. It is also called off when a fix run changes the commits because a review found problems: look at the changes, then merge. A toast shows the result the next time you open the page (ADR-048)
- A wait on a failed run (reason `error`) has a "Run again" button. Pressed while the reply field is empty, it posts a fixed reply asking to run again, and the agent does the same work over
- A wait that reached the limits of conflict fixes and of requeues (reason `conflict`) also has "Run again". Pressing it posts a fixed reply asking to resolve the conflict, and the agent resets its count of conflict fixes and fixes the conflict again
- The list and the selected issue update on their own while the page is open. A reply you are writing survives the updates
- A project icon comes before each reference. By default, it is the forge's avatar: on GitLab, the project's avatar (or the group's, if the project has none), and on GitHub, the owner's. The inbox service fetches it with the inbox token and keeps it in `~/.local/state/switchboard/project-icons/` for 24 hours. When it cannot fetch one, the first letter of the project name is shown. An `icon` on a project in the config takes precedence (ADR-055)

  ```yaml
  projects:
    - ref: gh:YOUR_GITHUB_USER/switchboard-sandbox
      icon: "<one emoji>"                   # an emoji is shown as it is
    - ref: gl:YOUR_GROUP/tools
      icon: ~/icons/tools.png               # an image file on the host (starts with / or ~/)
    - ref: gh:YOUR_GITHUB_USER/notes
      icon: https://example.com/notes.png   # an image URL (https:// only; no token is sent)
  ```

  Images may be PNG, JPEG, GIF, or WebP, up to 256 KiB. SVG is not supported
- "New issue" above the list creates an issue in any project in the config. For the start label, choose one of the config's `labels.ready`, `labels.plan`, and `labels.go`, or "No label (do not start)". By default, ready is selected. The inbox token creates the issue, so with a start label, the agent takes it up as it is (ADR-040). Without a label, the agent leaves the issue alone until you add a start label later (ADR-049)

The work is split between two services.

- `switchboard inbox serve`: holds the inbox token. Over a Unix socket (`/run/switchboard/inbox.sock`), it serves the APIs for the list, one issue, and replies, plus SSE that announces changes to the list. It caches the list for 60 seconds. Only while a page is connected over SSE does it fetch the list from the forges again and announce changes. With push notifications configured (`inbox.notify.fcm`), it fetches the list even with no page open. It does the same while a project's `merge` is `always` or `auto`, for the merge gate to judge. The interval is `inbox.refresh_interval`: 30 seconds by default, and 10 seconds at least
- `switchboard-web serve`: calls that API and serves the pages on a LAN address. It relays the SSE to the browser and holds no forge token

While a page is visible, requests to the forges continue. Each fetch runs one search per forge, then reads the comments of the issues it found, four at a time. When the tab goes to the background, the page closes the SSE, and once no page is visible, the requests stop.

By default (`inbox.read_mode: adaptive`), the inbox service does not read every issue on every fetch. It reads an issue at once when the search shows a change in its update time, its comment count, or its labels. It also reads, on every fetch, the running issues and the issues that changed within the last 10 minutes. For any other issue, the gap between reads doubles each time nothing has changed, from twice `inbox.refresh_interval` up to `inbox.idle_interval` (30 minutes by default). On GitHub, a comment list that has not changed comes back as 304, which does not count against the rate limit. With `inbox.read_mode: always`, every issue is read on every fetch.

```yaml
inbox:
  refresh_interval: 60s
  read_mode: adaptive   # or always
  idle_interval: 30m    # at least refresh_interval
```

When a forge cannot be read, the page keeps the rows it last read from that forge and shows a banner. When the forge answers that the API rate limit is used up, the inbox service stops reading that forge for the list until the limit resets, and the banner shows when it reads again. Replies, merges, and opening one issue still go to the forge.

The web inbox is the only part that opens a listening port on a host (ADR-036). Expose it only inside the LAN. This version does not authenticate users, so any device inside the LAN can reply under your name and create issues that start runs (ADR-040). The `Origin` and `Host` checks refuse replies and issue creation from outside web pages. Reads such as the list are also refused with 421 when the `Host` is not this address, to prevent DNS rebinding.

1. Write the listen address in `~/.config/switchboard/web.yaml`, giving this host's LAN IP address and port explicitly. Only loopback, private (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`), and link-local addresses are allowed. `0.0.0.0`, `[::ffff:0.0.0.0]`, global addresses, and `100.64.0.0/10` (used by Tailscale and others) are rejected. Host names are not accepted, so that the `Host` check compares against this one value. Open the page in the browser by this IP address too

   ```yaml
   listen: 192.168.0.82:8783
   ```

2. Install the two services. The inbox service gets only each forge's `inbox_token_ref` as credentials. `switchboard-web` on the `PATH` runs as the web inbox service, which holds no credentials

   ```bash
   switchboard service install --inbox
   switchboard service install --web
   ```

3. Open `http://192.168.0.82:8783` in the browser. If your firewall closes the port, open it to the LAN only. With firewalld, for example:

   ```bash
   sudo firewall-cmd --permanent --zone=public --add-rich-rule='rule family="ipv4" source address="192.168.0.0/24" port port="8783" protocol="tcp" accept'
   sudo firewall-cmd --reload
   ```

To serve HTTPS, name the certificate and its key in `web.yaml` (ADR-081). Both are absolute paths. The certificate is read once at start, so restart the web inbox service after a renewal. Open `https://192.168.0.82:8783` in the browser.

   ```yaml
   listen: 192.168.0.82:8783
   tls:
     cert: /etc/switchboard/web.crt
     key: /etc/switchboard/web.key
   ```

When you open the inbox by a name, or a reverse proxy in front ends TLS, write the address the browser sees as `public_url`. The `Host` and `Origin` checks, the way back from the login, and `Secure` on the cookies follow this value. The inbox no longer answers at the `listen` address. A path and a default port (`:443`, `:80`) are not accepted. The reverse proxy must pass `Host` and `Origin` on unchanged.

   ```yaml
   listen: 127.0.0.1:8783
   public_url: https://inbox.example.test
   ```

Check the state with `switchboard service status --inbox` and `--web`. To try it by hand, start `switchboard inbox serve`, then `switchboard-web serve`. The socket is then created at `$XDG_RUNTIME_DIR/switchboard/inbox.sock`, and `socket` in `web.yaml` sets its location.

#### Logging in with GitLab

With `inbox.auth` in `config.yaml`, the web inbox asks whoever opens it to log in with GitLab (ADR-059). Only members of the GitLab groups you name (including their subgroups) and the one `owner` can log in. Without it, the web inbox asks for no login, as before.

1. Register an application in GitLab. As an administrator, create it under `Admin > Applications`; otherwise, under `Applications` in your user settings. Make it confidential and choose the scopes `openid`, `profile`, and `api`. Write the redirect URI from `listen` in `web.yaml`, as in `http://192.168.0.82:8783/auth/callback`. With `tls`, start it with `https://`; with `public_url`, write `<public_url>/auth/callback`
2. Store the secret that GitLab shows in the Secret Service. `secret-tool` reads the secret from standard input

   ```bash
   secret-tool store --label='switchboard gitlab oidc' service switchboard/gitlab-oidc username token
   ```

3. Add `inbox.auth` to the config and reinstall the inbox service with `switchboard service install --inbox`. The secret also reaches the service as an encrypted credential

   ```yaml
   inbox:
     auth:
       client_id: <application ID>
       client_secret_ref: switchboard/gitlab-oidc
       member_groups: [team]
       admin_groups: [team/leads]
       owner: <your GitLab username>
   ```

Login uses the GitLab at `forges.gitlab.base_url`. Sessions live only in the inbox service's memory, so everyone has to log in again when the inbox service restarts. A session ends after 24 hours without use, or 7 days after login. Anyone removed from the groups is locked out at the next token refresh (about every 2 hours). The header shows the logged-in username and "Log out".

With neither `tls` nor an `https://` `public_url`, the web inbox listens over HTTP and the session cookie travels in plain text. Someone snooping on the same LAN can act as that user. When you use the login, serve the inbox over HTTPS (ADR-081).

In the Android app, the GitLab login page also opens inside the app.

#### Sharing the inbox with several people

With `inbox.auth`, several people can share one inbox (ADR-061). Replies, approvals, issue creation, and merges that the web inbox and the app send to GitLab run with the GitLab permissions of the person logged in. The forge records them as that person's actions. Writes by the agent use the permissions of the agent's token (the bot).

- The list and the issue page show only the GitLab projects that person can read
- GitHub projects are shown only to the `owner`. Writes to them use the GitHub inbox token
- Only people in `admin_groups` and the `owner` can edit the additional instructions and add projects. Everyone can open the Settings page. Others see only the "Display" section there, followed by "Only an admin can change the projects and additional instructions."
- Replies from people not in `trusted_authors` are posted, but they do not count as instructions to the agent. The page says so above the reply field
- An automatic merge runs under the identity of the person who pressed the button. Restarting the inbox service cancels it, and a toast says so the next time you open the page
- For each write from the web inbox, the audit log records a `web.action` line with the person who acted
- To approve from an Android notification's "Approve", open the app and approve on the page

Before setting it up, do the following.

1. Make the agent's identity a bot. Create a bot account or a Project Access Token, and write it in `forges.gitlab.agent_identity` and `token_ref` (or in the per-project override). Putting the agent's identity in `trusted_authors` is a config error. If you use the inbox alone and name only `owner`, with no groups, the agent can keep using your account (ADR-084)
2. Make the GitLab inbox token (`forges.gitlab.inbox_token_ref`) one with the `read_api` scope. With login configured, switchboard uses this token only for reads. If it keeps the `api` scope, `switchboard doctor` warns
3. Put the people whose replies should count as instructions in `trusted_authors.gitlab`. Include the `owner`
4. Check with `switchboard doctor` that there are no warnings

#### Refreshing the list on relay events

On a host with a relay ([Starting runs on replies right away with the relay](#starting-runs-on-replies-right-away-with-the-relay)), the inbox service can connect to the relay too. When a webhook event arrives, it fetches the list again without waiting for `inbox.refresh_interval`. Events that arrive within 2 seconds of the first one are combined into one fetch, and no fetch happens within 10 seconds of the previous one. Changes in projects without webhooks (GitHub projects, for example) still reach the page through the requests every `inbox.refresh_interval`. Connecting to the relay does not lengthen this interval.

The inbox service stays connected to the relay for as long as it runs. When an event arrives with no page open, it discards the cached list and fetches it the next time a page opens.

1. Create a token for the inbox service. It is separate from the agent's token and is stored at `switchboard/relay-<host>-inbox`. The screen shows the entry to add to `relay.hosts` (named `<host>-inbox`) and the entry to add to `inbox.relay`

   ```bash
   switchboard relay token add --inbox <host>
   ```

2. Paste the entries shown into `relay.hosts` and the `inbox:` section of the config file

   ```yaml
   relay:
     hosts:
       - name: <host>-inbox
         token_hash: sha256:<hex>
   inbox:
     relay:
       url: http://127.0.0.1:8782/events
       token_ref: switchboard/relay-<host>-inbox
   ```

3. Reinstall the relay and the inbox service. This token also reaches the inbox service as an encrypted credential

   ```bash
   switchboard service install --relay
   switchboard service install --inbox
   ```

The live-update state in the header changes with the relay's state as follows. Connections to and disconnections from the relay also appear in the inbox service's log (`journalctl -u switchboard-inbox.service`).

| Shown | Meaning |
|---|---|
| Live updates on (instant) | Connected to the relay. Changes in projects with webhooks show within seconds |
| Live updates on (every 30s) | Disconnected from the relay. Changes show every `inbox.refresh_interval` (the number is that interval in seconds) |
| Live updates on | `inbox.relay` is not configured |

#### Adding projects from the Settings page

The "Projects" section of the Settings page lists this host's projects. Each one shows whether it is cloned and which state labels are missing. With `inbox.project_root` in `config.yaml`, you can add projects from this section.

```yaml
inbox:
  project_root: ~/repos               # the parent directory for the clones of added projects
```

You enter only the reference (`gh:owner/repo` or `gl:group/project`) and a choice under "Starting with agent:ready". Three choices are offered: "Start with a plan if needed", "Always start with a plan", and "Implement right away", which stand for the `auto`, `always`, and `never` of `plan_first`. By default, "Start with a plan if needed" is selected. The inbox service checks with the inbox token that it can read the repository and looks up the default branch. Then it appends one entry to `projects` in `config.yaml`, with `path` set to `<project_root>/<repository name>`, `host` to this host, and `base_branch` to the default branch. Comments and other entries stay as they are, and the original file is kept as `config.yaml.bak`. For other keys such as `verify_command`, edit `config.yaml` by hand.

The inbox service refuses to add a project in these cases:

- The same project is already in the config
- No project on this host uses that forge yet. Add the project to `config.yaml` by hand and run `switchboard service install` again, so that the agent gets that forge's token
- The inbox token cannot read the repository
- Another project is already cloned at the same path

When you add a GitLab project on a host that uses the relay, the page tells you to run `switchboard relay hook add <ref>`. Until you register the webhook, switchboard handles the project by polling. GitHub webhooks do not reach the relay, so the page shows no such hint for GitHub projects.

The agent and the inbox service check `config.yaml` every 10 seconds and reload only `projects`, `agent.max_parallel`, and `agent.prefer_plan`, with no restart needed. For a new project, the agent clones it with its own token and creates the state labels before it takes up the project's issues. If that fails, it tries again at the next reconciliation. When it cannot clone, check the agent's token (for a fine-grained PAT, the repositories it covers). Other changes still take effect on restart. When `config.yaml` cannot be read (no permission, or no file), the process keeps the configuration in use and tries again every 10 seconds. It logs the same error once, and logs one line when the file can be read again. A `config.yaml` that does not validate is handled the same way: the error is logged once until the file is corrected. When the process reads a new `config.yaml` and starts to use it, it logs one line, `config: <path> read again`, which shows that the edit took effect.

### Concurrent runs and the queue

The host-wide `agent.max_parallel` (1 by default) and each project's `max_parallel` cap the number of concurrent runs. A project without its own value is capped only by the host-wide limit; otherwise, the smaller of the two values applies. Issues of a project at its limit are queued, and issues of other projects run first. Lowering a limit does not stop the runs already going.

When a slot frees up, the agent starts the oldest queued issue. With `agent.prefer_plan: true` (false by default), it starts queued plan runs first and puts implementation runs after them. A plan run is a run in plan-first mode that posts questions or a plan. The reordering applies only when taking from the queue; if a slot is free, an implementation run starts right away too. When the agent restarts, the times issues entered the queue are lost, and the issues re-enter in the order they are evaluated again.

Fix runs start ahead of the queue: those for a done issue whose PR/MR conflicts with the base, and those for a failed CI. They come before plan runs even with `agent.prefer_plan` on. Among fix runs, conflicts are fixed first. Fix runs post no queued comment; the agent only logs that they started waiting for a slot.

An issue that went back to the queue because its conflict fixes reached the limit is the exception: it lines up at the end of the queue like any other issue. Its label becomes `agent:ready`, and it gets the comment "The conflict fix went back to the queue". The inbox shows it as queued. When its turn comes, a conflict fix run starts and the comment goes (ADR-077).

```yaml
agent:
  max_parallel: 3
  prefer_plan: true   # take plan runs from the queue first
projects:
  - ref: gh:YOUR_GITHUB_USER/switchboard
    max_parallel: 1
```

When an issue is queued, the agent posts one comment on it that starts with "Queued:". Its text gives only whether the limit it hit is the host's or the project's, and the value of that limit. Labels stay as they are. The agent deletes this comment when the issue's turn comes and it starts, or when the start label is removed or the issue is closed. When the agent restarts, it deletes the comments the previous process posted, and posts them again for issues still queued. One log line marks an issue entering the queue, and another marks it starting from the queue.

### Android app and notifications

The Android app in `app/` opens the web inbox in a WebView. Its pages are the web inbox's own, so updating the web inbox updates the app too. On top of the web inbox, the app adds the following (ADR-047).

- It opens full screen from the home screen. Links outside the web inbox (forge pages, for example) open in the default browser
- Push notifications arrive for waiting and done issues. Tapping a notification opens that issue
- A notification of a plan waiting for approval has an "Approve" button, which replies with the approval word without opening the app. If the plan was posted again after the notification arrived, the app does not approve and tells you so
- A done notification has a "Merge" button, which opens the merge confirmation dialog in the app
- When the merge gate merges a PR/MR, one notification arrives too (see "The merge gate"). It has no button, and pressing it opens the issue

The inbox service sends the notifications through FCM. Telegram notifications come from the agent, so if you set up both, you get both. A notification carries only the issue reference, the wait reason, and the title, never the text of the question. These pass through Google's servers. Away from your home Wi-Fi, notifications still arrive, but the app cannot open the web inbox.

1. Create a Firebase project and register an Android app in it with the package name `io.github.uskanda.switchboard`. Save `google-services.json` outside the repository
2. In the Firebase console, under "Service accounts", create a private key (JSON) and store it in the Secret Service. `secret-tool` reads the key from standard input

   ```bash
   secret-tool store --label='switchboard fcm' service switchboard/fcm username token < firebase-adminsdk.json
   ```

3. Add `inbox.notify.fcm` to the config and reinstall the inbox service with `switchboard service install --inbox`. The key also reaches the service as an encrypted credential. With this setting, the inbox service fetches the list every `inbox.refresh_interval` even with no page open

   ```yaml
   inbox:
     notify:
       fcm:
         project_id: <Firebase project ID>
         credentials_ref: switchboard/fcm
   ```

4. Create a signing key. Keep the key and its passwords outside the repository

   ```bash
   keytool -genkeypair -v -keystore ~/keys/switchboard-app.keystore -alias switchboard -keyalg RSA -keysize 2048 -validity 10000
   ```

5. Build the APK. You need JDK 17, Android SDK platform 37 (package `platforms;android-37.0`), build-tools 37.0.0, and NDK 27.1. Install any that are missing with `sdkmanager "platforms;android-37.0" "build-tools;37.0.0" "ndk;27.1.12297006"`. Set `ANDROID_HOME` and `JAVA_HOME`, and pass the locations of the key and `google-services.json` in environment variables. If a variable is missing, the build stops before Gradle runs. The APK is written to `bin/switchboard.apk`

   ```bash
   export SWITCHBOARD_APP_KEYSTORE=~/keys/switchboard-app.keystore SWITCHBOARD_APP_KEY_ALIAS=switchboard
   export SWITCHBOARD_APP_KEYSTORE_PASSWORD=... SWITCHBOARD_APP_KEY_PASSWORD=...
   export SWITCHBOARD_APP_GOOGLE_SERVICES=~/keys/google-services.json
   make app-apk
   ```

6. Install the APK on the phone, open it, and enter the URL of the web inbox. Use the IP address and port of `listen` in `web.yaml`, with `http://` in front (for example, `http://192.168.0.82:8783`). With `tls` or `public_url`, enter the same address you open in the browser. At any other address, the `Host` check rejects the app. To change the URL later, tap "Address" at the top of the screen

The app sends notification token registrations and approvals to the web inbox with POST. Both go through the same `Origin` and `Host` checks as replies. As the `Origin`, the app sends the URL you entered.

### Display language

The web inbox shows Japanese when the browser's language is Japanese, and English otherwise. When a browser has several preferred languages, the web inbox goes down the list and uses the first one that is Japanese or English.

Under "Language" in the "Display" section of the Settings page, you can choose "Automatic", "日本語", or "English". "Automatic" follows the browser's language. The page switches to the chosen language without reloading. Each browser keeps its own choice, which is never sent to the server. On the login page, a button switches to the other language.

Everyone can open the Settings page. With `inbox.auth` configured, only people in `admin_groups` and the `owner` see the "Projects" section and the sections of additional instructions.

The Android app shows its own screens, its notification buttons, and the name of its notification channel in the device language. That is Japanese on a device set to Japanese, and English on any other. After you change the device language, the notification buttons switch the next time the app starts. The web inbox inside the app picks its language in the same way as in a browser.

The agent's issue comments and the Telegram notifications follow `comments.language` in the config (`en` or `ja`; `en` by default).

```yaml
comments:
  language: ja
```

Text that the web inbox posts to an issue is written in the language the page shows at that moment. This covers the answers to plan questions that "Send answers" posts, and the fixed reply that "Run again" posts. The agent reads replies in either language.

### Push and CI failures

After it opens a PR or MR and sets `agent:done`, the agent checks the CI of the commits it pushed every `poll_interval`. The interval stays the same while the agent is connected to the relay. When all CI has finished with no failures, it stops watching without writing anything. If any conclusion is `failure` or `timed_out`, it puts the issue back to `agent:running` and comments "The CI failed, so the agent fixes it (1/2)". Then it starts a fix run. The fix run gets the last 200 lines of the logs of the failed jobs (up to 3 jobs) as untrusted data. After the fix is pushed to the same PR, the agent watches the CI again.

An issue gets at most `agent.max_fix_attempts` fixes (2 by default). If the CI still fails after that many fixes, the issue waits with the reason `ci`. The comment carries the failed checks, a summary of each attempt, and the end of the logs. When a trusted person replies or the start label is put on again, the count starts over from 0. With 0, the agent fixes nothing automatically.

A conflict with the base comes back each time another PR is merged and the base moves on. So when the conflict remains after the last fix, the issue does not wait at once. It goes back to the end of the queue, and the agent fixes the conflict again when its turn comes. The fixes are then counted from 1 again, and the claim says, for example, "Taken up from the queue (requeue 1/2)". An issue goes back to the queue at most `agent.max_fix_attempts` times. If the conflict still remains, the issue waits with the reason `conflict`. A reply from a trusted person also starts the count of requeues over. A failed CI or a refused push never goes back to the queue (ADR-077).

If every check that failed on the PR also fails, under the same name, at the head of the base branch, the agent treats the base as red. It then starts no fix run and counts nothing. The issue stays `agent:done` and gets one comment saying that it waits until the CI of the base passes again. While the base is red, conflicts with it are not fixed either. Once the CI of the base passes, the agent merges the base into the PR's branch without starting claude, pushes, and watches the CI again. If that merge conflicts, it starts a conflict fix run, which counts as a fix.

When someone pushes other commits to the PR's branch from outside switchboard, for example a merge of the base made by hand, the agent watches the CI of the new head instead. Once that CI ends without a failure, the agent posts a done that names the new head and the commit before it, so that the inbox merges the new head. If that CI fails, or the PR conflicts with the base before then, the agent stops watching without writing anything and starts no fix run (ADR-078).

In these cases, the agent stops watching without writing anything:

- The PR is closed or merged
- No CI appears within 10 minutes of the push
- The CI has not finished 6 hours after the push
- The token cannot read the CI

When a push fails, git's output decides what happens next. A transient failure, such as a network error, is retried up to 3 times within the same run. If the issue branch on the remote has someone else's commits (non-fast-forward), the agent starts a fix run that merges that branch. Only `git merge` is allowed in that fix run, and the agent never force-pushes. A token without enough permission, or a rejection by a rule of the remote such as branch protection or a pre-receive hook, makes the issue wait with the reason `push`. The comment carries git's output and what a person needs to do.

```yaml
agent:
  max_fix_attempts: 2   # 0 turns automatic fixes off
```

### The review run after the CI

A project's `merge` says how far its PRs and MRs may be merged without a person: `always`, `auto`, or `never` (ADR-089). Without the key, the value is `never`, and nothing changes for the project. The key is read from `config.yaml` only; the web inbox cannot change it. In an `always` or `auto` project, the review run described here and the merge gate of the next section run. In a project that sets only `merge`, the gate only records its verdict and does not merge. Only where `merge_observe: false` is written does the gate merge a PR/MR that meets every condition. Start without `merge_observe`.

```yaml
projects:
  - ref: gh:you/app
    merge: auto        # always, auto, or never (the default)
```

In a project with `always` or `auto`, the agent starts one review run for each done commit of its own, once the CI of that commit has ended without a failure. In a repository without CI, the run starts when the agent stops waiting for one, 10 minutes after the push. The review run is a run of its own: a new session that is not shown what the run that made the change wrote about it. It gets the issue, the comments of trusted people, the base branch, and the commit. When the base branch has `.claude/merge-rules.json`, it also gets the `notes` of that file, never those of the PR's branch. A project at `always` gets them too, because the gate judges by the review's answer once it has lowered the level to `auto`.

The review run only reads. Its tools are `Bash`, `Read`, `Glob`, and `Grep`, and it may read files and the git history. It gets no web access, and none of the permissions you added with `allow_tools_extra` or from the web inbox (ADR-090). It reads the commit in a worktree of its own (`review-<issue number>`), which the agent makes for each review and removes afterwards. Files that an earlier run left uncommitted in the issue's worktree are not there. If the review run writes anything in its worktree, the agent drops its answer.

The run answers four things: the findings that stop a merge, whether the change touches sign-in, permissions, billing, visibility, the secrets of the CI, or data that cannot be restored, whether it touches a part of the project that does much harm when it breaks, and whether it serves the one purpose of the issue. The agent posts the answer as a comment on the issue. The issue stays `agent:done`, and you can merge at any time. A reply from a trusted person during the review stops it, and its answer is dropped.

When the review finds something that stops a merge, the agent puts the issue back to `agent:running`, comments "The review found something that stops a merge, so the agent fixes it (1/2)", and starts a fix run. The fix run gets the review's comment as untrusted data. These fixes count toward `agent.max_fix_attempts` together with the CI fixes. After the fix is pushed and its CI passes, the new commit is reviewed again. A fix run that finds the findings wrong and changes nothing still ends done and still counts. The same commit is then not reviewed again: the issue waits with the reason `review`, the comment repeats the findings and the fix run's answer, and a person decides whether the findings hold. If the review still finds something after the last fix, the issue also waits with the reason `review`, and the comment repeats the findings. A reply from a trusted person starts the count over.

In these cases, the agent posts a comment saying that the review gave no answer, and does not review the commit again:

- The run timed out, ran out of turns, or ended without an answer in the expected shape
- The run changed its worktree
- The Claude Code configuration of the commit differs from the base branch
- The rules file on the base branch has an unknown key or another shape

No review run starts in these cases:

- The commit was pushed from outside switchboard
- The PR/MR was merged or closed, or its head is no longer the done commit
- Another host made the change
- The CI did not finish within 6 hours of the push
- The done was already more than 6 hours old when the agent began to watch it, for example after a long stop
- `merge` was set after the CI of the commit had ended, and the agent has not restarted since

A review run takes one slot of `agent.max_parallel` and of the project's `max_parallel`. When none is free, it waits without a queued comment. When it hits a usage limit, nothing is posted, and the commit is reviewed after the pause. `agent status` does not list review runs; the audit log has `review.started` and `review.ended`, and the run's directory holds its prompt and output.

`agent.review` chooses the model and effort of review runs. An empty value falls back to `agent.model` and `agent.effort`.

```yaml
agent:
  review: { model: opus, effort: high }
```

### The merge gate

The inbox service judges the done issues of the projects whose `merge` is `always` or `auto` with the merge gate (ADR-089). In a project that sets only `merge`, the gate does not merge: it records its verdict and shows the reason in the web inbox (record only). Only in a project that sets `merge_observe: false` does the gate merge a PR/MR that meets every condition, with the inbox token. A person can still merge in both cases. Start a project as record only, read the record, then choose the projects to entrust to the gate.

```yaml
projects:
  - ref: gh:you/app
    merge: auto
    # merge_observe: false   # with this line, the gate merges; without it, record only
```

The gate judges every `inbox.refresh_interval`, also while no web page is open. It reads these from the forge with the inbox token:

- The state of the PR/MR: whether it is open, the branch it targets, its head, and whether it conflicts with the base
- The list of changed files, with the mode of each file
- The CI of the done commit, and the CI of the head of the base branch
- `.claude/merge-rules.json` on the base branch, for `auto` projects only

The gate does not read every kind of CI. On GitHub it reads the jobs of GitHub Actions and the commit statuses, not the check runs that other apps attach. On GitLab it reads the jobs of the commit's pipelines, not those of a downstream pipeline. A CI it does not read never holds a change, even when it failed. A repository with only such CI is treated as one without CI.

Of the issue's comments, the gate uses only the markers of the agent's done post and of the review note. It does not use the text of a comment, the title and description of the PR/MR, or the content of the diff.

The page of one issue in the web inbox shows the project's level and the reason the gate does not merge. The merge button stays as it was. In a `merge_observe` project, a change that meets every condition is shown as recorded only (reason `observe`). When the forge refused the merge, the page adds the forge's answer on one line.

The gate gives one of these reasons, the first that applies:

| Reason | Meaning |
|---|---|
| `stopped` | The gate is stopped: `inbox.merge_gate.enabled` is `false`, someone stopped it, or its state file cannot be read |
| `shared_inbox` | The inbox is shared: `inbox.auth` names groups |
| `observe` | Every condition is met. The project sets `merge_observe`, so the gate only records |
| `daily_limit` | Every condition is met. The gate merged `inbox.merge_gate.max_per_day` change requests in the project within the last 24 hours |
| `base_pending` | Every condition is met. The CI of the base branch has not ended since the gate's previous merge in the project. A change the gate passed over because it merged another one in the same round gets this reason too |
| `refused` | Every condition was met, but the forge refused the merge, for example because a protection rule asks for an approval. The forge's answer is shown with it |
| `forbidden` | The inbox token may not merge |
| `no_change_request` | The marker of the done post names no PR/MR or no commit |
| `edited` | The done post or the review note was edited by someone who is neither the agent nor a trusted person |
| `instruction` | A trusted person commented after the done post |
| `pushed` | A commit is not the agent's, or commits were added after the done post. A head that moved just before the merge gets this reason too |
| `not_open` | The PR/MR is not open |
| `wrong_base` | The PR/MR does not target the project's `base_branch` |
| `conflict` | It conflicts with the base branch |
| `computing` | The forge is still computing whether it conflicts |
| `unreadable` | The state of the PR/MR, the list of changed files, or the CI could not be read. A list that the forge cut short counts too, and so does a list with no file in it. A merge whose answer did not arrive, so that the gate cannot tell whether it merged, gets this reason too |
| `ci_pending` | The CI of the done commit has not finished. On GitLab, a manual job that may not fail and that nobody started counts too |
| `ci_failed` | The CI of the done commit failed. A cancelled check counts too |
| `no_ci` | No check succeeded, and the done post has no mark that `verify_command` passed |
| `base_red` | The CI of the head of the base branch is failing |
| `review_pending` | The review has not answered for the done commit yet |
| `review_error` | The review could not give an answer |
| `blocking` | The review found something that stops the merge |
| `floor` | The floor applies: the change touches one of the files below, or the review answered that it touches the floor of content |
| `unattended` | The issue comes from a scheduled check, and no trusted person commented on it |
| `rules_invalid` | The rules file could not be read or is not valid |
| `human_paths` | The change touches a file of the rules' `human_paths` |
| `too_large` | The change exceeds the rules' `max_lines` or `max_files` |
| `critical` | The review did not answer that the change stays away from parts whose failure costs a lot |
| `not_single` | The review did not answer that the change serves the single purpose of the issue |
| `not_judged` | Not judged yet: the inbox service has just started, or the forge could not be read |

A person merges the files of the floor, whatever `merge` says. Their names are compared without regard to case:

- The agent's instructions and guards, at any depth: `.claude/`, `.claude-plugin/`, `CLAUDE.md`, `CLAUDE.local.md`, `AGENTS.md`, `.mcp.json`
- Also at any depth: `CODEOWNERS`, `.gitattributes`
- At the root of the repository: `.github/`, `.gitlab/`, `.gitlab-ci.yml`, `.gitmodules`
- The paths in the project's `protected_paths_extra`, and everything under them
- Symbolic links and submodules, when the file is one before or after the change
- Files with a control character in their name

A renamed file is checked under both its old and its new name.

#### The rules file

For an `auto` project, the gate reads `.claude/merge-rules.json` on the base branch, never the copy on the PR/MR's branch. A PR/MR that changes the rules touches the floor, so a person merges it. Without the file, the review's answers alone decide. For an `always` project the file is not read.

```json
{
  "human_paths": ["migrations/**", "internal/billing"],
  "free_paths": ["docs/**", "*.md"],
  "max_lines": 300,
  "max_files": 20,
  "notes": ["A person reads every change to the billing arithmetic, however small"]
}
```

Every key may be left out. With an unknown key, or a file that is not JSON, the gate does not merge (reason `rules_invalid`).

| Key | Meaning |
|---|---|
| `human_paths` | A person merges a change that touches a file on these paths. Case is ignored |
| `free_paths` | Files on these paths do not count toward the lines and the files. When every changed file is on them, the review's `critical` and `single` are not asked for |
| `max_lines` | The most lines added and removed, in total |
| `max_files` | The most files changed |
| `notes` | Text for the review run. The gate does not read it |

A path is matched against the whole path from the root of the repository. `**` crosses directories; `*` and `?` stay within one. A path without `*` and `?` matches that file, and everything under the directory of that name. A person merges a renamed file when either of its names is on `human_paths`; it is on `free_paths` only when both names are.

#### What the gate merges

Once every condition is met, the gate merges the PR/MR at the commit of the done post. Just before the merge it reads the issue and the forge afresh, using nothing it kept. It merges the same way as the inbox's merge button. It touches no label and no comment of the issue.

The gate holds its merges back in three ways.

- It merges one change at a time in one project. After a merge, it waits for all the CI of the commit that landed on the base branch before the next merge in that project (reason `base_pending`). When no CI appears at all, it goes on after 10 minutes. In a repository that merges by fast-forward, it waits 10 minutes after each merge. When the CI of the base branch ends in a failure, the next change goes to a person with the reason `base_red`, and the level of the project is lowered by one step ("When a level is lowered")
- It merges at most `inbox.merge_gate.max_per_day` change requests (10 by default) in one project within 24 hours (reason `daily_limit`). Merges a person pressed are not counted
- When the forge refuses the merge, it shows the reason `refused` with the forge's answer. It tries again after 10 minutes, or when the issue changes

On a PR/MR it merged, the gate writes one comment as a record. It writes nothing on the issue. A comment it could not write does not undo the merge. The comment's language follows `comments.language`.

```markdown
### Merged by the merge gate

Switchboard's merge gate merged this pull request. No person pressed merge: every condition of the gate held.

- Level: `auto`
- Commit: `1f3c9ab52c0e4d7a9b1c3e5f7a9b1c3d5e7f9a1b`
- Rules: within the project's rules
- Size: 3 files, 42 lines
- Review: `blocking=0 floor=no critical=no single=yes`
- CI: 2 checks passed
```

You learn of a merge by the gate in these places.

- A toast in the web inbox, once for each merge
- A push notification, one for each merge, when `inbox.notify.fcm` is set. It has no button
- The `merged` lines of `switchboard inbox gate status`
- `gate.merged` in the audit log. A record comment that could not be written leaves `gate.comment_failed` too

Where the owner of the inbox token may pass the protection rules of a branch, the gate's merge passes them too: it is the same call as a person's merge. In a repository whose rules must hold, apply the rules to administrators as well. Whether a rule that requires an approval refuses the gate's merge has not been checked against a real forge (V75 in `docs/ROADMAP.md`).

#### Stopping the gate

You can stop the gate in two ways: the "Stop the gate" button on the settings page of the web inbox, and `switchboard inbox gate stop` on the host of the inbox service. Only an admin sees the button. The command does not read the configuration file, so it works while that file has an error. Once stopped, the gate neither judges nor merges, in any project. A running inbox service reads the stop before its next merge. The stop is kept in `inbox/gate.json` in the state directory and survives a restart of the inbox service. A person's merge works as before while the gate is stopped.

Only `switchboard inbox gate resume`, on the host of the inbox service, starts the gate again. The web inbox and the API have no way to resume it, so that a web inbox someone took over cannot widen what the gate does.

```console
$ switchboard inbox gate stop
the merge gate is stopped: it merges and judges nothing, in any project, until switchboard inbox gate resume
$ switchboard inbox gate resume
the merge gate runs again: a running inbox service judges and merges from its next listing
```

The gate also stops when `inbox/gate.json` cannot be read. `switchboard inbox gate status` names the file. Once the file is put right, the gate runs again. The gate stops too when it could not write the record of a merge, or a lowered level, to that file; the log of the inbox service says why. Fix the cause, then restart the inbox service.

The configuration can stop the gate as well. With `inbox.merge_gate.enabled` set to `false`, the gate neither judges, records, nor merges. This setting and `max_per_day` take effect when the inbox service restarts. The gate does not run either in an inbox shared with groups (`inbox.auth` names groups).

```yaml
inbox:
  merge_gate: { enabled: false }
```

#### When a level is lowered

The gate lowers the level of a project by one step when a merge it made there went wrong: `always` becomes `auto`, and `auto` becomes `never`. Two things lower it.

- The CI failed on the commit a merge of the gate put on the base branch. A failure and a timeout count; a cancelled check does not
- A commit that reverts a merge of the gate reached the base branch within 7 days of the merge. The gate counts what `git revert` writes, and what the revert buttons of GitHub and GitLab write

A merge is counted once for each of the two. A scheduled check that fails lowers nothing.

The gate goes by the stricter of the configured `merge` and the lowered level. Changing `merge` in the config does not take a lowered level away. In a project lowered to `never` the gate judges and merges nothing. You can still merge by hand.

A lowered level shows in these places.

- The settings page of the web inbox: the merge gate's section lists the project, its configured level, its level now, and the cause
- A push notification, one for each time a level is lowered, when `inbox.notify.fcm` is set. Pressing it opens the settings page
- The project's line in `switchboard inbox gate status`
- `gate.demoted` in the audit log

Once you have found and fixed the cause, put the level back on the host of the inbox service. The command does not read the config file: it writes only `inbox/gate.json` in the state directory. A running inbox service goes by the configured level from its next listing. The web inbox and the API have no way to put a level back.

```console
$ switchboard inbox gate status
gate: on (where merge_observe is false, it merges what meets every condition, at most 10 change requests a day in one project)
  as the configuration file says now: a running inbox service takes inbox.merge_gate and inbox.auth when it starts
projects:
  gh:you/site  always  lowered to auto since 2026-12-30 09:31 (the CI of the base branch failed after #41): switchboard inbox gate restore gh:you/site puts it back
...
$ switchboard inbox gate restore gh:you/site
gh:you/site goes by its configured merge again (the gate had lowered it from always to auto): a running inbox service takes it up at its next listing
```

The merge that lowered the level does not lower it again after that. For a project that is not lowered, the command changes nothing and names the projects that are. The audit log keeps the restore as `gate.restored`.

The gate reads a base branch every 10 minutes, so a revert can take about 10 minutes to lower the level. While the gate is stopped it reads neither the CI nor the base branch; once resumed it reads them, and counts a revert made within 7 days of the merge. The gate counts three kinds of commit as a revert:

- A commit whose message has `This reverts commit <hash>`, which is what `git revert` writes. The hash names the commit the gate's merge put on the base branch, or the commit of the PR/MR it merged. A shortened hash of 7 characters or more will do
- In a GitLab project, a commit whose message has `This reverts merge request !<number>`, which is what GitLab's revert button writes
- In a GitHub project, a merge commit that starts with `Merge pull request #<number> from <owner>/revert-<number>-<branch>`. This is what reaches the base branch when the pull request that GitHub's revert button opened is merged with a merge commit

A revert a person worded another way is not counted. On GitHub, a revert pull request merged by squash or rebase may not be counted either: the commit that reaches the base branch does not name the original pull request. A merge commit whose message was changed from GitHub's default form is not counted either. In that case stop the gate with `switchboard inbox gate stop`, or lower `merge` in the config yourself. V78 in `docs/ROADMAP.md` has what the forges write.

The gate reads the number of the PR/MR from the words of a commit message alone. A commit brought in from another repository that names a revert of the same number lowers the level, and so does the merge of a branch a person named `revert-<number>-...`. When a lowering has no cause you know of, read the commit named in the audit log, then put the level back with `switchboard inbox gate restore`.

#### Reading the record

Each time its verdict changes, the gate adds one line to `inbox/gate-observe.jsonl` in the state directory: the time, the issue, the number of the PR/MR, the commit, the level, the verdict, and the reason. The line holds no text of the issue or the PR/MR. The audit log gets the same as `gate.hold`. The line of a merge the gate made carries `merged`.

`switchboard inbox gate status` shows whether the gate runs, the projects it covers and the levels it lowered, the PRs/MRs it merged within the last 7 days, and how many verdicts it recorded. It reads the configuration and the state directory only.

```console
$ switchboard inbox gate status
gate: on (where merge_observe is false, it merges what meets every condition, at most 10 change requests a day in one project)
  as the configuration file says now: a running inbox service takes inbox.merge_gate and inbox.auth when it starts
projects:
  gh:you/app   auto    merge_observe (records only: merge_observe: false lets the gate merge)
  gh:you/site  always
merged: 1 change request(s) within 24 hours, 2 within 7 days
  gh:you/site#31  #32  9d2e7c1  always  2026-12-27 21:40
  gh:you/site#40  #41  4b8a0f3  always  2026-12-30 09:12
records: 14 verdict(s) of 9 commit(s) in /home/you/.local/state/switchboard/inbox/gate-observe.jsonl
```

`switchboard inbox gate report` sets the record beside what became of each PR/MR, one line for each commit. A commit the gate merged is listed as `merged by the gate`. A commit the gate judged `merge` at any time is listed as `merge`: in a project that only records, it is a commit the gate would have merged. Any other commit is listed with its last verdict. It reads the state of the PR/MR now from the forge, with the inbox token. `--json` writes the same rows as JSON.

```console
$ switchboard inbox gate report
ISSUE          CHANGE  COMMIT   LEVEL  VERDICT            SINCE
gh:you/app#50  #51     1f3c9ab  auto   merge              merged as judged
gh:you/app#52  #53     77e01d2  auto   hold: human_paths  merged as judged
gh:you/app#54  #55     c90b3f0  auto   merge              merged after more commits

gh:you/app: 3 commits judged; the gate would have merged 2 (1 merged as judged, 1 merged after more commits) and held 1
```

`SINCE` is what became of the PR/MR. `merged as judged` means that very commit was merged; `merged after more commits` means commits were added first. A change the gate judged `merge` that then got more commits, or was closed without a merge, is one the gate would have merged too early. Count those before you entrust a project to the gate. For a project with commits the gate merged, the last line counts the two apart, as in `the gate merged 1, would have merged 2`.

### Usage limits and quotas

When a run hits a usage limit of the AI service, the agent puts the issue back to `agent:ready`. It posts one queued comment that says the run stopped at a limit and when it resumes. The issue does not wait, and the agent sends no notification. Until that time, the host starts no new run. Issues that would have started in the meantime also get a queued comment with the resume time. Runs already going are not stopped. Once the time passes, the agent resumes the stopped issues in the same cycle. For an implementation run, it tells the new run in the prompt that the previous run stopped at a limit, and has it continue from the changes in the worktree. If the service does not say when the limit lifts, the agent waits for `agent.limit_wait` (30 minutes by default). The pause is kept in `pause.json` in the state directory and survives an agent restart. When a fix run for CI or a push hits a limit, the issue waits with the reason `error`, and the run does not count toward the automatic fixes.

With `claude.auth: api_key`, the agent adds up the cost of each run (the `total_cost_usd` that claude reports) by day and by month in `cost.json`. Once the total reaches `quota.daily_usd` or `quota.monthly_usd`, the host starts no new run until midnight (host time) of the next day or month. In the meantime, issues are queued with the reason `quota`. The agent checks only before it starts a run and never stops a run partway. With `subscription`, it does not count costs, and if you write `quota` anyway, `switchboard doctor` warns.

```yaml
agent:
  limit_wait: 30m       # how long to wait after a limit whose end is unknown
quota:                  # used only with claude.auth: api_key; a key left out is off
  daily_usd: 20
  monthly_usd: 300
```
