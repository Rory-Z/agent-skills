# Agent Skills

Personal agent skills and workflow harnesses in one repository.
The skills work independently of Go and the harnesses.

```text
skills/
├── daily-report/
├── emqx-pr/
├── optimize-github-ci/
├── pr-fix-loop/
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

## PR review and fixes

Use an authenticated `gh` from any directory, including outside a Git checkout.

```text
$pr-review-once https://github.com/OWNER/REPO/pull/123
$pr-review-loop 123 --repo OWNER/REPO
```

Inside a repository, a number alone uses the repository inferred by `gh`.
Omit the target to use the current branch's PR. Optional `--spec <path>`
selects a file at the reviewed head or an explicit absolute local path.

Both skills use the same [single-agent review](skills/pr-review-once/review.md).
Keep their source directories side by side when installing. They inspect the
remote diff of an open, same-repository PR without changing the caller's checkout.
They publish one SHA-bound Review Result per completed cycle. `pr-review-once`
stops there. After requesting changes, `pr-review-loop` waits for a new head
and reviews its full PR diff.

Run `pr-fix-loop` in the development session on the PR branch. It consumes
results from either skill and retains local worktree and push checks. When using
`pr-review-once`, request another review after the fix is pushed.

## PR loop prototype

Use [`pr-loop review`](docs/pr-loop.md#review-a-github-pr-without-publishing)
for one read-only review of a GitHub PR. It sends the PR diff and scope to
Codex, consumes model quota and prints a local JSON report. Add `--context`
to let the reviewer request up to four files from the same commit in one
batch. For a single Kustomize overlay, [`--evidence kubernetes-rendered`](docs/pr-loop.md#compare-an-inline-patch-with-a-ci-render)
can compare changed fields with a matching GitHub Actions artifact.

The [publication pilot](docs/pr-loop-publication.md) previews each plan
by default. **Adding `--publish` with the matching digest authorizes
real GitHub writes.** With `run <PR-URL> --comment-only`, the harness
can post one Review Result. It skips development history, fixes and
pushes. The full plan also authorizes scoped fixes and pushes. Test
that plan on a disposable PR you control.
Both plans accept [`--evidence kubernetes-rendered`](docs/pr-loop-publication.md#use-ci-evidence).
With this option, each confirmed push starts a fresh Review Session
with a new CI lookup. In either mode, the full plan can
[reuse file requests](docs/pr-loop-publication.md#review-after-a-fix)
while checking each file and the entire diff at the new commit.
`pr-loop resume <PR-URL>` stays within the original authorization.
`pr-loop status [<PR-URL>] [--watch]` reads local progress without a login.

Use Go 1.22 or newer and Git on Linux. Run the demo from this repository.

```sh
go run ./cmd/pr-loop demo
go test ./...
```

The demo creates a private temporary directory and prints its path. The
Fix Session uses a detached worktree. The harness checks the resulting
diff, commits, pushes to a local bare Git repository and reviews the new
head. The development checkout stays on its original commit. The final
line reports `review=pass` and `CI=pending` independently.

The demo simulates model responses, GitHub comments and CI state.
To exercise actual Codex CLI session creation, forking
and resume against a loopback provider, run the optional integration demo.

```sh
go run ./cmd/pr-loop demo --codex
```

The separate [real-model experiment](docs/pr-loop.md#run-a-real-model-on-a-synthetic-pr)
uses your Codex login and consumes model quota. It measures a local Go
pagination review, fix and re-review. GitHub and CI remain simulated.
Historical replays cover the [PR #2 polling failure](docs/pr-loop.md#replay-the-pr-2-head-waiter)
and [PR #4 recovery decisions](docs/pr-loop.md#replay-the-development-version-of-pr-4).
Both default to scripted controls. For a model evaluation, select a single
test with `-run` and set `PR_LOOP_MODEL` as shown in the guide.
The [snapshot replay](docs/pr-loop.md#replay-a-local-pr-snapshot) tests
one intentional edit on a local copy of a PR from another repository.
The fix must restore the original tree and pass a full second review.
The [publication replay](docs/pr-loop-publication.md#replay-the-full-plan-locally)
runs the full plan on both the original and the edited copy. It uses
real model calls, a simulated GitHub API and local Git remotes.
The [separate decision comparison](docs/pr-loop.md#separate-judgment-from-permission)
tests model recommendations and simulated human confirmation independently.

See [the guide](docs/pr-loop.md) for the native sandbox test,
worktree cleanup, fast-forward pulls and crash recovery. All automated
comment and push tests use local fixtures.
