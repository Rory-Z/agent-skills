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
review or fix rules. Installation leaves the standalone skills and your
configuration untouched.

## Set model defaults

For `review` and `run`, save your defaults in `~/.config/pr-loop/config.yaml`.
If you set `XDG_CONFIG_HOME`, use `$XDG_CONFIG_HOME/pr-loop/config.yaml`.

```yaml
model: gpt-6.3-astra
effort: low
```

Each command reads the file at startup. Override either setting for one
invocation with `--model` or `--effort`. Choose an effort supported by
the selected model. Without a configured model, pass `--model`. The
default effort is `low`. For a full `run`, use the model from the
development session.

```sh
url=https://github.com/OWNER/REPO/pull/123
pr-loop review "$url"
pr-loop review "$url" --effort high
```

These commands use model quota and **never post a GitHub comment**.
The terminal shows progress on stderr. To read only the Markdown
body, run `pr-loop review "$url" | jq -r .body`.
To post a Review Result, [preview a comment-only run](docs/publication.md#review-and-comment-once).

If the diff leaves a question open, the reviewer can request one batch
of up to four files (256 KiB total) from the reviewed commit. For example,
it can check a caller outside the diff. Only a request adds a second model turn.
Both `run` modes support the same requests.

Only `model` and `effort` belong in this file. Review and fix calls ignore
the Codex user configuration. A publication plan records both settings.
Preview again after changing either value. `resume` uses the saved plan.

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

From a Codex development session in Rex, use the optional
[`$pr-loop` skill](../../skills/README.md#launch-automatic-review-and-fixes-from-codex)
to authorize one full run. The skill verifies the plan and launches it
without a second prompt. Ask for a preview only to skip execution. The skill adds
[`--notify-dev`](docs/publication.md#return-the-result-to-codex) to queue
the outcome in that session. A plain `pr-loop run` leaves this off.

Use [`pr-loop review`](docs/guide.md#review-a-github-pr-without-publishing)
for a read-only review and a local JSON report. It sends the PR diff,
scope and any requested files to Codex. Review only repositories you can
share with the model. For a single Kustomize overlay,
[`--evidence kubernetes-rendered`](docs/guide.md#compare-an-inline-patch-with-a-ci-render)
can compare changed fields with a matching GitHub Actions artifact.

When invoked directly, [`pr-loop run`](docs/publication.md) previews each
plan by default. **Adding `--publish` with the matching digest authorizes
real GitHub writes.** With `run <PR-URL> --comment-only`, the harness
can post one Review Result. It skips development history, fixes and
pushes. The full plan also authorizes fixes across the repository and
pushes to the PR branch. Fixes can add, edit, move and delete regular
text files outside the original diff, including CI workflows, repository
instructions and the Spec. Check the [validation rules](docs/publication.md#review-and-fix)
and test the plan on a disposable PR you control.
Both plans accept [`--evidence kubernetes-rendered`](docs/publication.md#use-ci-evidence).
With this option, each confirmed push starts a fresh Review Session
with a new CI lookup. In either mode, the full plan can
[reuse file requests](docs/publication.md#review-after-a-fix)
while checking each file and the entire diff at the new commit.
`pr-loop resume <PR-URL>` stays within the original authorization.
`pr-loop status [<PR-URL>] [--watch]` reads local progress without a login.
`run` reports token usage without a token limit. A full run can push at
most twice. If a run is [blocked](docs/publication.md#when-a-run-is-blocked),
use `pr-loop status <PR-URL>` to inspect the findings, retained worktree
and command to preview a new run. `resume` cannot restart a blocked run.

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
