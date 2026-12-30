# Agent skills

```text
skills/
├── daily-report/
├── emqx-pr/
├── optimize-github-ci/
├── pr-fix-loop/
├── pr-loop/
├── pr-review-loop/
├── pr-review-once/
└── weekly-report/
```

The active skill directories are symbolic links to these folders, so edits in
this repository take effect without copying files between locations.

To install after cloning, link each skill to the directory used by the target
agent:

```bash
ln -s /path/to/agent-skills/skills/daily-report ~/.codex/skills/daily-report
ln -s /path/to/agent-skills/skills/weekly-report ~/.codex/skills/weekly-report
ln -s /path/to/agent-skills/skills/emqx-pr ~/.agents/skills/emqx-pr
ln -s /path/to/agent-skills/skills/optimize-github-ci ~/.codex/skills/optimize-github-ci
ln -s /path/to/agent-skills/skills/pr-review-loop ~/.codex/skills/pr-review-loop
ln -s /path/to/agent-skills/skills/pr-review-once ~/.codex/skills/pr-review-once
ln -s /path/to/agent-skills/skills/pr-fix-loop ~/.codex/skills/pr-fix-loop
ln -s /path/to/agent-skills/skills/pr-loop ~/.codex/skills/pr-loop
```

Pi CLI also discovers skills from `~/.agents/skills`:

```bash
ln -s /path/to/agent-skills/skills/daily-report ~/.agents/skills/daily-report
ln -s /path/to/agent-skills/skills/weekly-report ~/.agents/skills/weekly-report
ln -s /path/to/agent-skills/skills/emqx-pr ~/.agents/skills/emqx-pr
ln -s /path/to/agent-skills/skills/optimize-github-ci ~/.agents/skills/optimize-github-ci
ln -s /path/to/agent-skills/skills/pr-review-loop ~/.agents/skills/pr-review-loop
ln -s /path/to/agent-skills/skills/pr-review-once ~/.agents/skills/pr-review-once
ln -s /path/to/agent-skills/skills/pr-fix-loop ~/.agents/skills/pr-fix-loop
```

Add future skills under `skills/<skill-name>/`, then create the matching link.

## Launch automatic review and fixes from Codex

[Install the CLI](../harnesses/pr-loop/README.md#install) and link
[`pr-loop`](pr-loop/SKILL.md) as shown above. In the original Codex
development session, use either form.

```text
$pr-loop
$pr-loop https://github.com/OWNER/REPO/pull/123
```

Omit the URL when the current branch has one open PR. **Either form authorizes
one run without a second prompt.** The skill verifies the plan and launches
the harness in a separate Rex window. To inspect the plan without launching,
ask for a preview only.

The Fix Session inherits development history. The harness can publish Review
Results and push fixes outside the original diff. These can include changes
to CI workflows, repository instructions and the Spec. Pushes can trigger CI.
Follow progress with `pr-loop status <PR-URL> --watch`. By default the skill includes
[`--notify-dev`](../harnesses/pr-loop/docs/publication.md#return-the-result-to-codex)
to return the summary to this session. This can start an additional model
turn. Request Rex-only output when invoking the skill to skip this message.

## PR review and fixes

Use an authenticated `gh` from any directory, including outside a Git checkout.

```text
$pr-review-once https://github.com/OWNER/REPO/pull/123
$pr-review-loop 123 --repo OWNER/REPO
```

Inside a repository, a number alone uses the repository inferred by `gh`.
Omit the target to use the current branch's PR. Optional `--spec <path>`
selects a file at the reviewed head or an explicit absolute local path.

Both skills use the same [single-agent review](pr-review-once/review.md).
Keep their source directories side by side when installing. They inspect the
remote diff of an open, same-repository PR without changing the caller's checkout.
They publish one SHA-bound Review Result per completed cycle. `pr-review-once`
stops there. After requesting changes, `pr-review-loop` waits for a new head
and reviews its full PR diff.

Run `pr-fix-loop` in the development session on the PR branch. It consumes
results from either skill and retains local worktree and push checks. When using
`pr-review-once`, request another review after the fix is pushed.
