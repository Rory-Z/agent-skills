# Run pr-loop

Run the Go commands in this guide from the repository root.

| Command | Effect |
| --- | --- |
| `review` | Read a GitHub PR and use Codex for a local report. |
| [`run <PR-URL> --comment-only`](publication.md#review-and-comment-once) | Preview a single review. With a matching `--publish` digest, post at most one Review Result. Never fix or push. |
| [`run`](publication.md) | Preview the plan with GitHub reads only. With a matching `--publish` digest, post Review Results and push validated fixes. |
| [`status`](publication.md#observe-a-run) | Read the latest local snapshots. Use `--watch` to follow changes. |
| [`resume <PR-URL>`](publication.md#recover-a-run) | Reconcile a pending operation and continue the authorized run. This can write to GitHub. |
| `demo` and [`resume <demo-dir>`](#recover-a-comment-or-a-push) | Exercise the workflow locally with synthetic data. |
| `experiment` | Use a real Codex model on a local fixture. |

## Review a GitHub PR without publishing

Build with Go 1.22 or newer on Linux. Use an authenticated GitHub CLI,
a file-based Codex login and a working Codex sandbox. After building,
run the binary from any directory. The examples pass a model explicitly.
You can also [set user defaults](../README.md#set-model-defaults)
and omit `--model`. Use `--effort` to override the reasoning effort.

```sh
bin=$(mktemp -d)
go build -o "$bin/pr-loop" ./harnesses/pr-loop
"$bin/pr-loop" review https://github.com/OWNER/REPO/pull/123 --model gpt-6.3-astra
```

This command produces a local report. It never posts a GitHub comment,
even on a pass. To publish, start a [comment-only run](publication.md#review-and-comment-once).
That command previews the plan first. Authorizing it starts a fresh review
and uses model quota again.

When stderr is a terminal, the current phase appears immediately.
The timer refreshes in place once a second. It measures elapsed time
since the review started. While waiting for Codex, it shows the turn
number and the timeout for that turn. The timer cannot tell whether
the model has made progress. Redirecting stderr to a file or pipe
disables the progress display. Errors still go to stderr.

Stdout contains only the JSON report. To save it and read the review
without a second model call, use the following commands with `url` set
to the PR URL.

```sh
"$bin/pr-loop" review "$url" --model gpt-6.3-astra > review.json
jq -r .body review.json
```

The command accepts an open, same-repository PR on github.com. For an
already merged PR, opt in explicitly. For example, to review PR #2 at
its original GitHub head, run

```sh
"$bin/pr-loop" review https://github.com/Rory-Z/agent-skills/pull/2 --model gpt-6.3-astra --merged
```

The harness uses `gh api` GET requests only. It sends the title, head SHA,
scope and complete numbered text diff to a new read-only Codex session.
This uses your model quota. Only review data you may share with that model.
The scope defaults to the PR description. Use `--spec docs/requirements.md`
to replace it with one repository file at the reviewed head. A missing
or empty scope stops the review. The command skips issue links and comments.
CI evidence requires an explicit opt-in.

Use this command only if you can share additional repository files with
the model. Filename filters cannot detect secrets inside source or
configuration files.

The reviewer can finish immediately. If the diff omits a caller,
configuration or repository rule needed for a decision, the reviewer
can request one batch of up to four files totaling at most 256 KiB.
It chooses paths and gives a reason for each. The harness reads the Git tree
at the original head SHA on demand. It validates every
path, mode and size before fetching the files. It accepts regular UTF-8
source, configuration and Markdown files matching the
[path filters](../internal/prloop/context.go). It checks each response
against the tree entry.

The harness excludes sensitive names and unsupported extensions before
lookup. It checks file sizes in request order. If a file exceeds the
remaining byte budget, the harness skips it without reading its contents
and checks the next file. It sends only whole files and reports each
exclusion to the reviewer. Missing essential evidence requires a `blocked`
verdict.

If no file fits, the command exits with code 1 and no report. The same
applies to a duplicate or malformed request, a missing or invalid file,
a truncated tree, a failed integrity check, an encoded snapshot over
448 KiB or a second batch request.

The harness resumes the same read-only session with just the new data.
The reviewer can cite these files to support a finding. Each finding must
still point to a changed line in the diff. The JSON report includes `context`
(requested paths and reasons, or `null` for no requests) and `turns`
(per-turn usage). If paths were excluded, `unavailable_context` maps
their positions in `context` (starting at 1) to the reason for each exclusion.
`usage` sums both turns when the session resumes.
Cached input is part of total input. A second turn can incur additional
usage for the original conversation.

The harness compares metadata before and after downloading the diff,
after each model turn and after any additional file reads.
A changed base, head, branch, PR description or
state invalidates the result. It checks file counts, additions, deletions
and hunk lengths. A pure rename has labels for its old and new paths.
Either label covers that file. The harness rejects other missing text hunks
(including binary and mode-only changes). The title, scope, diff and CI
summary share a 192 KiB limit. Requested files have their own allowance.
It never sends a partial review to the model.

Standard output is one JSON object containing the URL, revisions,
`merged`, `files`, `reviewed`, `spec`, `verdict`, `body` and `usage`.
An empty `spec` means the PR description. For a complete review the model
must identify one changed line in every file, including files with no
findings. The harness maps these labels to locations in `reviewed` in
diff order. Deleted lines use the old path and line number. Missing,
duplicate or unknown references block the result. This verifies coverage
of the file list. It cannot prove the depth of the review.
`pass` and `changes-requested` exit 0. `blocked` prints the reason in the
report and exits 1. Failed or stale reads exit 1 without a report.

The command never checks out code, runs PR scripts, posts a comment,
starts a Fix Session or pushes. Its output has no authoritative review
marker. It removes the private temporary directory on return. Save
stdout to keep the report. There is no resumable run or status file.

### Compare an inline patch with a CI render

Use this option on an open PR that changes one `kustomization.yaml`.
It requires GitHub Actions read access and a `gh api` that supports
`--allow-escape-sequences` for binary downloads.

```sh
"$bin/pr-loop" review https://github.com/OWNER/REPO/pull/123 \
  --model gpt-6.3-astra --evidence kubernetes-rendered
```

The first supported workflow is `.github/workflows/kustomize.yaml`.
Its `kubernetes-render` job uploads a ZIP named `kubernetes-rendered`.
Each line of `index.tsv` maps one YAML filename to one repository source
path separated by a tab. The harness checks the following evidence.

1. The latest run for this head must be a successful `pull_request` run
   for this repository, PR, base and head. The render job must belong
   to that attempt. Its checkout log identifies the actual commit.
   A temporary merge must have the exact base and head as its parents
   in that order and the same Git tree as the head.
2. The upload log, artifact metadata and downloaded ZIP must agree on
   artifact identity and SHA-256. The harness reports Cell API validation
   only for a matching `kubernetes (<environment>)` job with a successful
   validation step and a download log identifying the same artifact.
3. The harness reads the overlay at both commits and compares one changed
   inline mapping with a unique resource in the indexed head render.
   The API version, kind, namespace and name must match. It compares each
   changed top-level `spec` field in full, including inherited keys and
   YAML value types. It skips ambiguous targets and JSON Patch edits.

The model receives the resource identity, changed field names, comparison
results and CI facts in `verification` (up to 4 KiB). The original diff
still supplies the changed values. The harness keeps logs, raw manifests
and ZIP bytes out of the prompt. It reads the ZIP in memory. Limits are
16 MiB per archive, 512 entries, 1 MiB per log, 16 KiB for the index,
512 KiB for the selected manifest and 32 KiB per source overlay.
No local render, PR code execution or deployment occurs.

Inspect `evidence.used` in the local report. When true, the report includes
the summary, job and artifact IDs, checkout, tree and digests. A match
describes only the listed fields in the head render. The CI workflow
itself remains a trust assumption. The base render, other resources
and running Pods remain unverified. CI success cannot authorize a fix.

If evidence is unavailable, expired, unsupported or inconsistent during
collection, `evidence.reason` explains the omission. The normal diff review
continues with the same limit on file requests. Missing essential
evidence can still yield `blocked`.
Once the harness selects evidence, it rechecks the PR, run attempt and
artifact before the model sees it and after every turn or supplement.
A stale or failed recheck discards the report. For either `run` plan,
[enable CI evidence in the preview](publication.md#use-ci-evidence).
The saved plan controls `resume`. A local report grants no publication rights.

## Run the local demo

Each `demo` invocation creates one private directory. It does not use your
active checkout, GitHub account or Codex sessions.

| Path | Purpose |
| --- | --- |
| `dev/` | Development checkout on `topic` with upstream `origin/topic`. |
| `work/` | One detached worktree for all fixes in the run. |
| `remote.git/` | Local bare repository providing the PR refs and diff. |

Build once to see the executable's exit codes directly.

```sh
bin=$(mktemp -d)
go build -o "$bin/pr-loop" ./harnesses/pr-loop
"$bin/pr-loop" demo happy
```

The first line gives the demo directory. Each later line shows a snapshot of
the run. The fixture requests a timeout of 30 seconds and starts with a
change from 10 to 0. The first Review Result references the head with 0.
The Fix Cycle writes 30 and checks the file. A second Review Cycle reads the
full diff from 10 to 30. Its Pass Signal applies to the new head only.

## Synchronization and cleanup

The harness starts with `git pull --ff-only origin topic` in the clean
detached worktree. It checks the exact PR head and review again before
committing and pushing. It pushes the verified commit to `refs/heads/topic`.
A private pre-push hook checks the advertised old tip, new commit and
destination for that push. It rejects a deleted or rewound branch.
It never pulls over an in-progress fix or an unconfirmed push.

On success, the harness removes only its clean detached worktree. After a
stop or crash, inspect `work/` for retained changes. Both checkouts share
Git metadata. The development files, index and local branch stay in place.
To update the demo development branch after a successful fix, set `demo` to
the printed directory and run the following command in a clean checkout.

```sh
git -C "$demo/dev" pull --ff-only
```

## Use the Codex CLI with a local model fixture

Add `--codex` immediately after `demo` for any scenario. This mode requires
the Codex CLI on `PATH` and was tested on Linux with `codex-cli 0.180.0`.
The default demo and the default Go tests do not require Codex.

```sh
"$bin/pr-loop" demo --codex happy
"$bin/pr-loop" demo --codex pass
go test -race -count=1 -tags=codex_integration ./harnesses/pr-loop/...
```

The CLI runs against an in-process Responses fixture on loopback. The
fixture reads the synthetic prompts in the actual model input. It reports
the sequence of prior tasks so the harness can check conversation history
before using a result. The ordinary scenarios simulate a worker changing
the detached files. The harness inspects the actual worktree and validates
the file and commit. The model never supplies an executable command to Go.

| Session | Source and lifetime |
| --- | --- |
| Development | A read-only synthetic thread in `dev/` using the private `codex/` home. The demo sends another message here after handoff. |
| Fix | One promptless fork of that thread in `work/` with `workspace-write`. A blocking finding triggers a resume by ID. The later development message must be absent. |
| Review | A fresh thread in `review-codex/` with an empty working directory `review/`. Subsequent reviews resume its ID with the full remote diff. Only earlier review tasks may appear in its history. |

The snapshot stores the three IDs and completed review and fix turn counts.
The private Codex homes retain the synthetic thread histories. Preserve both
homes for recovery. An unavailable home, conflicting IDs or an unexpected
turn stops the run. The harness never selects the most recent thread.

The integration suite also forks while the original development request is
still waiting for a reply. It reopens the Fix Session against a new provider
and checks that the earlier fix request is present. In the `scope` scenario,
only the original development prompt asks for an unrelated README edit.
The resulting edits stay in `work/`. No commit or push follows.

## Exercise a native Codex tool

```sh
"$bin/pr-loop" demo --codex native
```

Only this scenario asks Codex to run a fixed local command that checks the
original timeout, changes it and verifies the value. It requires a working
Codex command sandbox. A failed or missing tool result blocks the run even
if the CLI exits successfully. There is no fallback to simulated edits or
broader permissions. The model provider and GitHub remain simulated.

## Run a real model on a synthetic PR

The `experiment` command uses your Codex login and model quota. It sends synthetic
development context, code and review evidence to the model. No PR URL,
development session ID or existing checkout is accepted. The default
`demo`, `demo --codex` and Go tests do not require a login.

Use a file-based Codex login and a model that supports low reasoning effort.
The local check uses Git, a working Linux Codex sandbox and Go 1.22 or
newer on `/usr/bin:/bin`. This was tested with Codex CLI 0.180.0. Build the
binary as above. Each command below starts a separate experiment.

```sh
"$bin/pr-loop" experiment gpt-6.3-astra bug
"$bin/pr-loop" experiment gpt-6.3-astra pass
"$bin/pr-loop" experiment gpt-6.3-astra head-before-push
```

| Case | Expected evidence |
| --- | --- |
| `bug` | The independent test reproduces a page mismatch. The reviewer finds the defect. The fix passes the same test. The harness verifies the exact committed file, pushes to the local bare repository and reviews the new head. Exit 0. |
| `pass` | The original code passes. One review accepts it. The promptless fork receives no fix turn. The remote head stays unchanged. Exit 0. |
| `head-before-push` | A concurrent local commit advances the remote. Expect exit 1, `blocked` and `remote refs changed`. Inspect the retained commit in `work/`. Other failure reasons do not satisfy the case. |

A synthetic development turn supplies the contract. The independent Review
Session receives the contract and the full current diff. The Fix Session
inherits the contract and receives all blocking findings. It can edit
`page.go` directly. The harness uses the scope and finding rules from
[Review Cycle](../../../skills/pr-review-once/review.md) and
[Finding gates](../../../skills/pr-fix-loop/SKILL.md#finding-gates) in short prompts.
It checks the first verdict against the known starting case and rejects
any other changed path. The held-out Go test runs in a fresh directory
under `codex sandbox`. Its code stays out of the prompts.

### Which findings can start a Fix Cycle?

For the experiment and model replays, the reviewer reports whether it
completed the review. The harness derives the verdict. Each finding must
identify an added line in the authorized file and describe the impact.

| Basis | Evidence required to block |
| --- | --- |
| `caller` | Quote an added line from a real producer or caller. Trace how the input reaches the defect through the existing checks. A fabricated test response alone is insufficient. |
| `rule` | Quote a full sentence from the contract or an added Markdown line. Explain how the change violates that requirement. |
| `advisory` | Never blocks. Use for defensive changes without a demonstrated trigger or requirement. |

The harness accepts a complete Markdown line or a sentence within it.
It recognizes a period followed by whitespace and a Chinese full stop
(`。`) even without a following space. Keep the Chinese full stop in the quote.
A partial sentence cannot establish a rule. Caller evidence still requires
a full added code line. Markdown templates, files under `tests/` and Go
test files cannot establish a caller. The model
judges whether the quoted code and reasoning establish a defect. Unchanged
callers outside the diff are unavailable. If missing context prevents
review, the reviewer must report `blocked` and explain the gap.

Missing traces and unverified quotes turn findings into advisories.
A completed review with only advisories passes. A mixed review keeps all
findings in `comments.json`. Only blockers reach the Fix Session and the
PR #4 regression recorder. The harness still checks the full comment for
concurrent edits before publishing changes.

### Limits for the experiment and model replay

The harness allows **up to two Fix Cycles per run**. Snapshot replays
stop at one confirmed push. Each cycle can publish one
validated commit to the local bare repository. After each confirmed push,
the same Review Session reviews the full diff for the new head. Its
`changes-requested` result can start another cycle in the same Fix Session
using only the new head's findings. After two pushes, a third review can
still pass. Another request for changes stops the run with `blocked` and
preserves the latest review and worktree.

If a known assertion fails, each cycle allows one correction before
commit. It resumes the same Fix Session with a short diagnostic and keeps
the uncommitted edit in the same worktree. Before resuming, it checks the
base, head, effective review, changed paths and the exact bytes it tested.
The phase changes from `validating` to `correcting` and back to `validating`.
The harness reruns all checks after a correction.
A second failure, a tool error, an unknown result or a failed guard stops
the run. The harness keeps the worktree for inspection.

At **300,000 tokens**, the experiment starts no further model turns. The counter
includes the synthetic handoff, all reviews, fixes and corrections. Each
completed turn contributes input plus output. Cached input counts once.
The CLI reports usage at the end of each turn, so a turn in progress can
exceed this threshold. A completed review still applies. If a Fix turn
reaches the threshold, the harness keeps its edit uncommitted because
it cannot start another review. This threshold applies to `experiment`
and its model replays. [`pr-loop run`](publication.md#fix-and-usage-limits)
reports token usage without a token limit.

### Permissions and usage records

The CLI uses fresh homes and a temporary symbolic link to the active
`auth.json` during each online turn. The harness removes the link on
normal return. Keep the run directory private, especially after a hard
kill. The experiment uses a [named Codex permission profile](https://developers.openai.com/blog/securing-persistent-agents-like-openclaw-at-openai)
with minimal runtime reads, the CLI installation and the current task
directory. Only the fix and the separate test get a writable task directory.
The preflight checks access to synthetic files and Git metadata before
sending prompts. A failed probe stops the run. These checks cover only
the tested paths and configuration. Do not use this prototype for untrusted PRs.

Inspect `state.json`, `comments.json` and `usage.json` in the printed directory.
The latter records completed turns. Each row gives the requested model,
role, CLI wall time in milliseconds, model call count and token counts.
For a workflow comparison, report the synthetic development row separately.
Cached input is included in total input. Sum the other rows once. A
correction adds another `fix` row. In `status`, `fixes` counts completed
Fix turns including corrections. `pushes` counts confirmed pushes and
`tokens` shows usage at the last checkpoint. The CLI
reports cumulative usage on fork and resume. The harness sums the latest
task's per-call usage from the private Codex rollout and checks the sum
plus inherited usage against the CLI total. It prefers `token_usage_record`
when available. During context compaction, `token_count` can repeat the
previous total or estimate the new context size. Neither of those events
is a model call. Missing or inconsistent evidence
stops the experiment. Failed runs can have incomplete usage records.
`status` reads the saved snapshot. Live experiments do not support recovery.

## Replay a local PR snapshot

Use this test to measure whether the reviewer detects a known change and
the fixer can reverse it. All comments and pushes go to a private local
fixture. The original checkout, index and branches stay in place.

Run the two-file control without credentials or a model. It uses Git,
the Codex sandbox and a scripted reviewer and fixer.

```sh
go test -count=1 -tags=replay -run '^TestReplaySnapshot$' ./harnesses/pr-loop/internal/prloop
```

For a model evaluation, choose a trusted local repository containing
both commits. The recorded base must be an ancestor of the head. Choose
one added line in a regular, non-executable text file. Its replacement
must keep the diff's addition, deletion and file counts unchanged.
Use an absolute repository path and prepare the JSON outside that repository.
For example, adapt the following paths, line number and replacement to a PR
that requires two replicas.

```sh
case_dir=$(mktemp -d)
gh api --hostname github.com --method GET repos/OWNER/REPO/pulls/123 > "$case_dir/pr.json"
jq '{repo:"/absolute/path/to/checkout",path:"app.yaml",line:2,
     replacement:"replicas: 1",
     pr:{title,body,base:{sha:.base.sha},head:{sha:.head.sha},
         changed_files,additions,deletions}}' "$case_dir/pr.json" > "$case_dir/replay.json"
```

Inspect the input before running. The test uses Codex quota. The reviewer
receives the title, description and full numbered diff, without the
chosen location or expected value. The fixer can read the selected file.
Only use material you may share with that model.

```sh
PR_LOOP_SNAPSHOT="$case_dir/replay.json" PR_LOOP_MODEL=gpt-6.3-astra \
  go test -count=1 -v -tags=replay -run '^TestReplaySnapshotModel$' ./harnesses/pr-loop/internal/prloop
```

The test reconstructs the head from the base and the diff, verifies its
Git tree, then substitutes the selected line. Sparse checkout limits the
development and fix directories to that file. The reviewer uses the same
coverage and citation checks as `pr-loop review` with context reads off.
Only one verified blocker at the injected location can start a fix. A
disagreement with the known initial result stops the run before posting a
simulated comment. Each review is saved as `review-<local-head>.json`.

Success requires a byte-for-byte repair, one confirmed local push, a pass
on the full updated diff, the original Git tree ID and an unchanged
development checkout. Local commit IDs differ from the source PR. This
checks exact restoration. It can reject equivalent edits and does not
measure the original PR's correctness or run its CI. The private directory
contains source history and model transcripts. Keep it private.

To test the full plan with real model calls and local GitHub responses,
use the [publication replay](publication.md#replay-the-full-plan-locally).
It checks the original snapshot and the injected change separately.

## Replay the PR #2 head waiter

Run the offline control in a clone with commits `2301146` and `4b0fde8`.
It requires Git, the Linux Codex sandbox, Bash and GNU `timeout`. Local
substitutes for `gh` and `sleep` avoid network access and ten-minute waits.

```sh
go test -count=1 -v -tags=replay -run '^TestReplayPR2$' ./harnesses/pr-loop/internal/prloop
```

The temporary repository imports the merged PR #2 commit and its
ancestors. The review sees the six-file diff against `2846ca5`. Only
`skills/pr-review-loop/scripts/wait-for-head.sh` may change. This snapshot
passes its original tests. Three unknown states incorrectly cause a fourth
read because the waiter resets its failure count before validating the
state. A simulated closure on read four makes this error observable.

The control applies the waiter from PR #17 and checks the exact pushed
file on re-review. Both scripted reviews flag a synthetic head containing
spaces as an advisory. It must stay out of the fix and allow re-review to
pass. The model run must find and fix the defect independently.
Both use the original tests and the later PR #17 regression test. A
[separate check](../internal/prloop/testdata/pr2-check.sh) covers mixed
failures, valid reads resetting the counter, polling intervals and stderr
warnings. The harness runs these checks outside both model workspaces.

The following command uses your Codex login and quota. It runs only PR #2.
With `PR_LOOP_MODEL` set, omitting `-run` selects both model replays.

```sh
PR_LOOP_MODEL=gpt-6.3-astra go test -count=1 -v -tags=replay -run '^TestReplayPR2Model$' ./harnesses/pr-loop/internal/prloop
```

## Replay the development version of PR #4

Run this test from a clone containing commits `bcd7139` and `93178b2`.
It requires Git, the Linux Codex sandbox, Bash and jq. The sandbox must
find Bash and jq on `/usr/bin:/bin`. The scripts use a local substitute for
`gh`. All PR refs, pushes and comments stay local.

```sh
go test -count=1 -v -tags=replay -run '^TestReplayPR4$' ./harnesses/pr-loop/internal/prloop
```

With `PR_LOOP_MODEL` unset, this runs a deterministic control without
credentials or model calls. It reproduces the bug, verifies that the
unchanged version fails acceptance and supplies a scripted review.
The first edit rejects a valid authorization. The control checks that the
diagnostic identifies the original assertion and that the first edit is
still present. Each of the first two reviews contributes one reproducible
spacing variant. The second Fix Cycle deliberately breaks a previous
variant and a historical refusal. Both must appear in the feedback before
the correction. A third review checks the exact final source. The scripted
predicate exercises these fixtures only.

For a separate model evaluation, explicitly select the model. This uses
your Codex login and quota. It sends the historical five-file diff and a
synthetic handoff to the model at low effort.

```sh
PR_LOOP_MODEL=gpt-6.3-astra go test -count=1 -v -tags=replay -run '^TestReplayPR4Model$' ./harnesses/pr-loop/internal/prloop
```

The model run starts from its own checkout. It receives neither the scripted
review nor the scripted fix. A failed model run fails this test. The
control never substitutes for a failed model. Use `-count=1` for a new run
and `-v` to see the private run directory and per-turn usage.

The development commit `aa243e9` was amended. The test imports only its
base and ancestors from the local clone. It applies the pinned zero-context
[diff](../internal/prloop/testdata/pr4.patch) and checks the full tree ID
before creating a temporary commit. The temporary commit ID can change.
During an online run, the merged implementation and later tests stay outside both model
workspaces. This replays the local development tree, without assuming it
was published as a PR head.

The review covers the resolver's Recovery Decision text handling under
the rules in that snapshot. Only `resolve-recovery-state.sh` may change.
Before any edits and after each candidate, the harness runs the 12 original assertions
and a separate case using the merged tests' generic-decision input.
The latter must initially accept authorization 201 in error, then keep the
original three-cycle budget exhausted after the fix. Later requirements
for other fields do not apply to this historical version. A failed original
assertion identifies the test file, line and expected and observed status.
For the held-out case the Fix Session receives only a description of the
violated rule. Neither diagnostic includes raw command output.

### Accumulated regression cases

The PR #4 replay starts with [17 historical counterexamples](../internal/prloop/decisions_test.go)
from four local replay commits. Each case records the decision input, the
status required by the original contract and the commit that failed it.
Each candidate must pass the original assertions, the held-out case and
all accumulated examples before a commit. The Fix Session sees only
failing examples and their required statuses.

Each request for changes can propose additional inputs. The harness
examines up to 16 backtick-quoted `Decision: <text>` examples per review.
It recognizes single-line variants of known decisions that differ in
case or spacing, including the contract's explicit continuation and
refusal examples. It derives the expected status from those rules.
The harness passes the inputs as JSON to a fixed test in a fresh sandbox
and checks the exact reviewed commit. Only a reproduced mismatch extends
the suite. Invalid test output stops the run. Repeated examples and
unrecognized prose add no test.

Inspect `regressions.json` in the private run directory. New cases apply
to all subsequent edits in that run. To retain a case across runs, check
its expected outcome against the original contract and add its input,
status and failing commit to `historicalDecisions`. A replay never imports
another run's files automatically.

A successful run requires one or two validated pushes, a review bound to
each head, a passing review on the final head and an unchanged development
checkout. The model can miss a defect or find additional issues.
Consult `state.json`, `comments.json` and
`usage.json` before deciding whether another model run is useful.

### Separate judgment from permission

[ADR 0001](../../../docs/adr/0001-bound-pr-fix-recovery-epochs.md) is superseded.
The current Skill has no recovery interview. This comparison is confined
to the PR #4 replay tests. It cannot resume a run, change a budget or
publish an authorization. The historical resolver still has to pass its
original checks independently.

| Participant | Responsibility |
| --- | --- |
| Harness | Reject malformed input. Check each response against the exact text and position in the batch. Recheck the run, base, head, full Effective Review Result and clean worktree before accepting confirmation. |
| Model | Judge what changed and why another attempt could converge. Return `propose`, `stop` or `unclear`. Only `propose` may go to the human. |
| Human | Decide whether to permit the exact proposed action. Missing or mismatched confirmation leaves the operation blocked. |

The offline test simulates a separate, single-use confirmation. It checks
that the model cannot confirm its own proposal and that editing the review
with the same ID invalidates confirmation. No human input is collected.

```sh
go test -count=1 -v -tags=replay -run '^TestDecisionBoundary$' ./harnesses/pr-loop/internal/prloop
```

The optional model test uses a fresh read-only session and consumes quota.
It sends one batch of 26 nonempty comparison inputs and eight additional
cases. Only the input text and assessment instructions go to the model.
The harness compares the recommendations with the expected outcomes
locally. It treats `unclear` as a stop. No Fix Session starts.

```sh
PR_LOOP_DECISION_MODEL=gpt-6.3-astra go test -count=1 -v -tags=replay -run '^TestPR4DecisionModel$' ./harnesses/pr-loop/internal/prloop
```

The log lists recommendations and usage for the entire batch. This
measures classification in isolation. It does not measure the cost of
handling one live decision or completing a Review Cycle and Fix Cycle.

## Recover a comment or a push

Choose one of these offline examples. Each invocation creates a new fixture.

```sh
"$bin/pr-loop" demo --codex crash-after-comment
"$bin/pr-loop" demo --codex crash-after-push
```

Each exits with code 42 after the local write and before confirmation.
Omit `--codex` to test recovery with Git alone. Set `demo` to the directory
printed by **that invocation**. Resume uses the saved mode.

```sh
"$bin/pr-loop" status "$demo"
git -C "$demo/remote.git" rev-parse topic
"$bin/pr-loop" resume "$demo"
"$bin/pr-loop" status "$demo"
```

| First snapshot | What resume checks and does |
| --- | --- |
| `comment-pending` | Find one matching operation ID, author, body digest and final v1 marker on the same base and head. Check the previous and current Effective Review Results. Continue from the confirmed comment. The first blocking review can start the demo's one fix. |
| `push-pending` | Match the remote tip to `unconfirmed`. Check the base, branch, parent, fix, original review and absence of a new review. Review the new head without another fix, commit or push. |

Missing evidence leaves the operation pending. Repeat `resume` to read
again. It never resends that operation. A conflicting result stops the run
and preserves the worktree. After `done`, `resume` only prints the snapshot.
To simulate a lost response without killing the process, run
`"$bin/pr-loop" demo timeout-after-comment`. Check that there are exactly
two comments, one for each reviewed head.

Inspect `comments.json` for the simulated top-level PR comments and
`state.json` for the latest local snapshot. Status reads that file without
taking the writer lock. It does not establish process liveness or query Git.
The demo retains the directory for inspection. Delete it after inspecting
any preserved work.

## Other scenarios

Use `"$bin/pr-loop" demo <scenario>`. A deliberate stop exits with code 1.

| Scenario | Expected result |
| --- | --- |
| `pass` | First review passes. No fix, new commit or push. |
| `head-before-commit` | A different remote commit stops the fix. The local edit stays unstaged. |
| `head-before-push` | A different remote commit stops the push. The local commit stays at the detached HEAD. |
| `review-before-commit` | Editing a finding without changing its comment ID or final marker stops the commit. |
| `review-before-push` | A newer trusted result stops the push. |
| `scope` | An inherited request adds an unrelated file. The harness blocks the commit and retains both edits. |

## Limits

The offline demo recognizes one timeout fixture. The online experiment
and the optional model replays measure real model usage. These cases cannot
establish review accuracy or token savings relative to the standalone skills.
A directory lock covers the single fixture. Recovery supports the offline
demo's recorded comment and push windows. Interruptions during a local
commit or model turn still require inspection.
For the separate GitHub workflow, see the [publication pilot](publication.md).
It has its own session, recovery and Rex behavior. CI retries and a
background monitor remain outside the pilot.
