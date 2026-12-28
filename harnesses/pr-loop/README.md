# pr-loop

Run a Review Session independently of development. For an authorized
Fix Cycle, the harness uses a private checkout and a copy of the
development session.

## Install

Use Go 1.22 or newer, Make and Git on Linux. From the repository root,
install or update the CLI with the following command.

```sh
make install
```

The default destination is `~/.local/bin/pr-loop`. Add `~/.local/bin`
to your `PATH` or choose another directory with
`make install GOBIN="$HOME/bin"`. Reinstall after changing the embedded
review or fix rules. Installation leaves the standalone skills untouched.

## Try the local demo

Run the installed command from any directory.

```sh
pr-loop demo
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
pr-loop demo --codex
```

For development, run `go run ./harnesses/pr-loop demo` and
`go test ./harnesses/pr-loop/...` from the repository root.

## Review or update a GitHub PR

Use [`pr-loop review`](docs/guide.md#review-a-github-pr-without-publishing)
for one read-only review of a GitHub PR. It sends the PR diff and scope to
Codex, consumes model quota and prints a local JSON report. Add `--context`
to let the reviewer request up to four files from the same commit in one
batch. For a single Kustomize overlay, [`--evidence kubernetes-rendered`](docs/guide.md#compare-an-inline-patch-with-a-ci-render)
can compare changed fields with a matching GitHub Actions artifact.

The [publication pilot](docs/publication.md) previews each plan
by default. **Adding `--publish` with the matching digest authorizes
real GitHub writes.** With `run <PR-URL> --comment-only`, the harness
can post one Review Result. It skips development history, fixes and
pushes. The full plan also authorizes scoped fixes and pushes. Test
that plan on a disposable PR you control.
Both plans accept [`--evidence kubernetes-rendered`](docs/publication.md#use-ci-evidence).
With this option, each confirmed push starts a fresh Review Session
with a new CI lookup. In either mode, the full plan can
[reuse file requests](docs/publication.md#review-after-a-fix)
while checking each file and the entire diff at the new commit.
`pr-loop resume <PR-URL>` stays within the original authorization.
`pr-loop status [<PR-URL>] [--watch]` reads local progress without a login.

## Experiments and replay

The separate [real-model experiment](docs/guide.md#run-a-real-model-on-a-synthetic-pr)
uses your Codex login and consumes model quota. It measures a local Go
pagination review, fix and re-review. GitHub and CI remain simulated.
Historical replays cover the [PR #2 polling failure](docs/guide.md#replay-the-pr-2-head-waiter)
and [PR #4 recovery decisions](docs/guide.md#replay-the-development-version-of-pr-4).
Both default to scripted controls. For a model evaluation, select a single
test with `-run` and set `PR_LOOP_MODEL` as shown in the guide.
The [snapshot replay](docs/guide.md#replay-a-local-pr-snapshot) tests
one intentional edit on a local copy of a PR from another repository.
The fix must restore the original tree and pass a full second review.
The [publication replay](docs/publication.md#replay-the-full-plan-locally)
runs the full plan on both the original and the edited copy. It uses
real model calls, a simulated GitHub API and local Git remotes.
The [separate decision comparison](docs/guide.md#separate-judgment-from-permission)
tests model recommendations and simulated human confirmation independently.

See [the guide](docs/guide.md) for the native sandbox test,
worktree cleanup, fast-forward pulls and crash recovery. All automated
comment and push tests use local fixtures.
