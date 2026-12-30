# Publish a Review Result with or without fixes

**Experimental.** The publishing code can write to GitHub. Local tests use
an in-memory GitHub API, a bare Git repository and a loopback model
provider. Live trials confirmed a `blocked` result in comment-only mode
and a `pass` in full mode. Both left the PR head unchanged. Live fixes
and pushes remain unverified. Use a disposable PR you control to test them.

For a local model report, use [`pr-loop review`](guide.md#review-a-github-pr-without-publishing).
That report cannot authorize a write. To check a plan without calling a
model, use the preview below.

## Preview the plan

Use Go 1.22+ on Linux with Git, an authenticated GitHub CLI and the
installed `~/.agents/skills/prune-tests/SKILL.md` inspection rules.
Build from the root of this repo. The binary embeds the review checks
and fix gates from the skills. Rebuild it after changing those contracts.
Both plans use the [model defaults](../README.md#set-model-defaults)
unless you override them with `--model` or `--effort`. Check the resolved
`Model` and `Effort` in the preview. The same pair applies to review and fix.

Choose an open, same-repository PR and an explicit Spec at its head.
Replace the fictional values in these examples.

```sh
bin=$(mktemp -d)/pr-loop
go build -o "$bin" ./harnesses/pr-loop
url=https://github.com/OWNER/REPO/pull/123
```

### Review and comment once

```sh
set -- run "$url" --comment-only --model YOUR_MODEL --spec docs/requirements.md
"$bin" "$@"
```

Look for `"CommentOnly":true` and `Maximum 0 pushes`. The authorized
run reads the diff and head-pinned files through the GitHub API. It
starts an independent Review Session and can post one top-level comment.
It requires no push permission, development history or Git checkout.
It rejects `--from`, `--check` and `--notify-dev`. A request for changes
ends the run without starting a Fix Session. A separate fix loop can
act on a comment from a trusted publisher. Stop any such loop before
a comment-only trial.

The GitHub tree must be complete. Both plans use the same
[review evidence rules](#sessions-and-limits).

### Review and fix

For the full plan, supply the development thread UUID, the Spec and a
trusted check. **A full plan authorizes fixes across the repository.**
The Fix Session can extract a module, move or delete files and update
callers and tests outside the original PR diff.

```sh
dev=11111111-2222-3333-4444-555555555555
set -- run "$url" --from "$dev" --model YOUR_MODEL \
  --spec docs/requirements.md \
  --check 'test "$(cat timeout-seconds.txt)" = 30'
"$bin" "$@"
```

- Use the same model as the development thread. Its session history
  must be readable in the selected `CODEX_HOME`.
- The PR's reported base commit must match the base branch tip for fixes.
  The preview checks this before issuing a digest. Git checks it again at
  checkout and before writes. If the branch moves, inspect the PR and
  preview again once the refs agree. The harness never rebases the PR.
- Only the current run's confirmed `changes-requested` result can start a
  fix. Encourage refactoring across files when it simplifies the fix within
  the requested scope. Advisories and a `blocked` verdict never authorize edits.
- Fixes can add, edit, move or delete regular text files. Existing files
  must retain their mode. The harness checks both paths of a move. It
  rejects links, submodules, ignored files and changes to protected paths.
  These include the Spec, repository instructions, hidden paths such as
  `.github/workflows` and sensitive names such as `server.json.vault`.
  [Fix paths](../internal/prloop/grant.go) use ASCII letters, digits,
  underscores, slashes, dots and hyphens. The [tree checks](../internal/prloop/pilot_commit.go)
  also reject binary patches, invalid UTF-8 and apparent `sk-` API keys.
  These checks cannot detect all secrets inside files.
- Supply a trusted `--check` command for the authorized change. It runs
  under `/bin/sh -ec` in an isolated checkout of the staged tree without
  Git metadata or network access. The timeout is one minute. The check uses
  `PATH=/usr/bin:/bin:/usr/local/bin` regardless of the launching shell.
  Exit status 127 often means a command is missing from that path. Use a
  self-contained check that fails on the original defect. Prefer an existing
  end-to-end scenario. Verify its artifact before the temporary checkout is
  removed. Keep secrets out of the command. The preview, process arguments,
  terminal history, private run record and
  [blocked run details](#when-a-run-is-blocked) can contain it.

### Use CI evidence

Both plans accept `--evidence kubernetes-rendered`. Append it to the
arguments above and preview the new plan before authorizing any write.

```sh
set -- "$@" --evidence kubernetes-rendered
"$bin" "$@"
```

Check for `"Evidence":"kubernetes-rendered"` in the plan. The preview
reads no Actions data. Changing this option changes the approval digest.
Omit it to keep the default review and its existing authorization.

The authorized run needs Actions read access. It applies the
[same workflow, artifact and field checks as the read-only review](guide.md#compare-an-inline-patch-with-a-ci-render).
It accepts a single changed `kustomization.yaml`. A full run also checks
that the CI tree matches the head tree in the private Git repository.
Only job logs and artifact downloads can follow one redirect to a signed
HTTPS URL on the supported GitHub Actions storage hosts. The download
request carries no GitHub credential. An unsupported download skips the
comparison.

The comparison covers the reviewed head. A comment-only review can still
inspect that snapshot if the base branch has advanced. An earlier render
cannot verify a new merge tree.

The reviewer receives the field comparisons and can still request the
usual batch of files. The Fix Session receives the same comparison for
the commit under review. It describes the state **before** the edit.
The approved check, file limits and publication rules still apply.
The harness rechecks the selected run attempt and artifact around review
turns, before editing and before each comment, commit or push. A failed
recheck stops further writes. An already dispatched write still needs
reconciliation.

The initial review never waits for CI. After a confirmed push, the
harness discards the previous comparison. If the new workflow is pending
or the run list is still empty, the harness polls at 15-second intervals
for up to five minutes. It checks the PR between polls. Network requests
can add time. Missing, expired or unusable evidence at collection time
leaves the normal review and file request available. The reviewer can
return `blocked` if required facts remain unavailable.

## Authorize one run

In Codex, invoking [`$pr-loop`](../../../skills/pr-loop/SKILL.md) authorizes
one full run. The skill checks the preview and supplies its digest to Rex
without a second prompt. A preview-only request stops before launch.
The instructions below cover direct CLI use.

Both previews read GitHub metadata, the Spec and all top-level conversation
comments. They create no checkout, session or run record. Preview does
not check whether Codex will run or whether the token can write.
Publishing requires a file-based Codex login and a working native sandbox.
The pilot rejects unexpected CLI warnings. The integration suite uses
Codex CLI 0.180.0.

The publishing account is trusted. Repeat `--trusted-reviewer LOGIN`
to detect competing Review Results from other accounts. A trusted
comment cannot grant write permission or replace an independent review.

Verify the mode, PR, repository and account IDs, refs, base, head, Spec,
model and prior result. The account must be able to read the repository
and checks, and create a top-level comment. The pilot reads the github.com
token through `gh auth token`. Use the narrowest credential for the trial.
For fixes, also check the development session, command, repository-wide scope,
Git destination and branch permissions. The full plan uses the same
token for Git over HTTPS. Avoid targets that require local Git hooks,
signed commits or a different Git identity.

**The next command sends review data to Codex and can publish comments.**
Comments can notify subscribers. **The full plan can also push commits.**
A push can trigger the repository's workflows, deployments or other
integrations. When you authorize those effects, copy the digest from
the preview.
Do not automatically pipe preview output into publication.

```sh
digest=REPLACE_WITH_THE_REVIEWED_DIGEST
"$bin" "$@" --publish "$digest"
```

The digest binds the model, effort, mode, review rules, evidence option and limits,
fix gates, check, session ID and push limit. It detects changes between preview and
launch. Anyone who can read the plan can compute this digest. The caller
controls authorization. A changed plan requires a new decision. A URL, a
PR description, a model response and a session ID cannot independently
authorize a run.

Preview the plan again after a change to the review instructions, validation
`PATH` or run limits. Plans from versions with a token limit require a new preview.
Use the original binary to reconcile pending writes under the original rules.
Status can still read earlier file-specific plans. To start a new run,
preview the repository-wide plan and authorize its new digest. The CLI
rejects the retired file-list option to avoid silently widening permission.

The command runs in the foreground. To keep the development terminal
available, launch the approved command once in a separate
[Rex block](https://www.superlogical.com/rex/docs/reference/cli) instead.
Use the same host, user, login files, binary and state directory.
Do not pass tokens through Rex arguments or environment options.

```sh
rex run --focus=false --keep-open --shell=none --cwd "$PWD" --label pr-loop -- \
  /usr/bin/env "CODEX_HOME=${CODEX_HOME:-$HOME/.codex}" \
  "XDG_CONFIG_HOME=${XDG_CONFIG_HOME:-$HOME/.config}" \
  "XDG_STATE_HOME=${XDG_STATE_HOME:-$HOME/.local/state}" \
  "$bin" "$@" --publish "$digest"
```

The new block must have gh and Codex on its PATH. Fixes also require Git.
A Rex block ID only confirms block creation. Check status for `reviewing`
in comment-only mode. With fixes, wait for `handed-off` or a later phase
before treating the fork as complete. Check status before launching
anything again. Do not run standalone loops against the same PR.

## Return the result to Codex

The [`$pr-loop` skill](../../../skills/pr-loop/SKILL.md) adds `--notify-dev`
to the full plan. Direct CLI runs default to no message. The preview binds
delivery to the `--from` UUID and the original `CODEX_HOME`. Recovery uses
that destination even from a different terminal.

After saving `done`, `blocked` or an unconfirmed write, the harness uses
[`codex queue`](https://learn.chatgpt.com/docs/developer-commands#codex-queue)
to send a short snapshot. It includes the last confirmed head, review,
fix and push counts, CI at exit and a link. It omits findings, raw errors
and the approved check. Recovery guidance grants no permission to act.

The message can start an extra turn using the development session's model.
That usage is separate from the harness token count. A busy thread processes
the message after its current turn. A loaded thread can process it after
the terminal closes. The harness never forces an unloaded thread to resume.

Delivery is best effort. The run records the attempt before enqueueing.
Repeated recovery of the same pending write sends no duplicate. A new
outcome can send another summary. A crash or queue failure can leave a
message undelivered. Check Rex or `pr-loop status` for the saved outcome.

## Observe a run

```sh
"$bin" status
"$bin" status "$url" --watch
```

Status reads local records without a model call, login or Git operation.
It reports the last confirmed head, Review Result and permalink when
known, CI snapshot, completed cycles, push and token counts, saved time,
pending operation, reason and any remaining worktree. A watch reads
every two seconds and prints changes. A single-PR watch exits when the
writer stops. An unfiltered watch continues until interrupted.

| Signal | Meaning |
| --- | --- |
| `writer=running` | Linux reports the saved PID and process start time. |
| `writer=no-progress-for-5m` | The process exists. No checkpoint for five minutes. Inspect the current phase before intervening. |
| `writer=stopped` | The recorded writer exited or the PID now belongs to another process. Check the phase before resuming. |
| `writer=unknown` | The process record could not be verified. |
| `review=none  prior=pass (#…)` | A Review Result for this head existed before the run. This run has no confirmed result yet. |
| `push-pending` | `unconfirmed` is the commit awaiting verification. `head` and `pushes` still show the last confirmed values. If the writer stopped, [check the remote commit before resuming](#recover-a-run). |
| `waiting-ci` | A push was confirmed. Check `evidence=waiting until=…` for the deadline on the new head. |
| `evidence=used` | The review selected the listed run, attempt and artifact. Check the separate CI snapshot for overall status. |
| `evidence=skipped` | The reason in parentheses explains why the review proceeded without a comparison. |
| `done` | The authorized work finished. A comment-only run can end with `pass` or `changes-requested`. Check the verdict and CI separately. |
| `blocked` | [Inspect the findings and preserved work](#when-a-run-is-blocked) before starting another run. |

When `REX_BLOCK` is present and standard output is a terminal, the
writer emits [OSC 7501](https://www.superlogical.com/rex/docs/build/program-status)
with `app=pr-loop` after saving progress. It sends `working` on phase
changes, `done` on completion with the verdict and CI, and `error` on a
blocked or unconfirmed exit. The message uses the PR number and fixed workflow
labels. It excludes commands, error details, credentials and model text.
Rex controls notifications. A crashed process cannot report its own
exit. The pilot installs no background monitor.

The harness samples [check runs](https://docs.github.com/en/rest/checks/runs#list-check-runs-for-a-git-reference)
and [combined status](https://docs.github.com/en/rest/commits/statuses#get-the-combined-status-for-a-specific-reference)
for the reviewed SHA. It reports `none`, `pending`, `success`, `failure`,
`skipped` or `unknown`. Incomplete or inconsistent check evidence yields
`unknown`. This snapshot does not refresh after exit or establish merge
eligibility. There is no CI retry, merge, release or deployment command.

## Sessions and limits

| Component | Responsibility |
| --- | --- |
| Development Session | Supply context once for fixes only. Its checkout, index and conversation remain available. |
| Review Session | Review the entire diff from a separate Codex home and empty directory. Reuse the thread by default. With CI evidence enabled, start a fresh thread at each new head. |
| Fix Session | Only for fixes. Fork the selected development history once. Verify only blocking findings and edit the detached worktree. |
| Harness | Own credentials, permission decisions, state, checks, Git writes and Review Result publication. |

For fixes, the harness copies the development history and required parent
prefixes at handoff. The developer can continue afterwards. Later messages and
uncommitted files do not travel to the Fix Session. Use a thread whose
history may be shared with the selected model.

With the evidence option, a fresh review receives the last confirmed
blocking findings for rechecking, even if the new comparison is unavailable.
The previous review thread and its CI summary stay out of the new thread.
Supplemental reads use the current review thread. The Fix Session keeps
its development context and prior edits across pushes. Its instructions
limit CI evidence to the current request.

The harness refuses new model prompts containing an apparent `sk-` API
key, including in requested configuration files. This narrow check does
not inspect inherited history or tool results. Check the selected history
and repository for sensitive data before handoff.

Both plans start with the title, PR description, complete numbered text
diff, Spec and applicable repository documents. The reviewer can request
one batch of up to four files (256 KiB total). It receives no development
history or PR conversation. The Spec and repository documents each have
a 64 KiB budget. The initial review has a 192 KiB limit. The complete
snapshot, including JSON encoding and requested files, is limited to
448 KiB. Unsupported or incomplete diffs stop the run.

Each review reads one tree at its exact head. Comment-only runs use the
GitHub API. Full runs read the private Git object database, including for
follow-up requests. Neither reads the developer's working files. A new
head starts a fresh lookup. Both plans apply the same
[path, mode and size checks](../internal/prloop/context.go).

For [mixed file requests](guide.md#review-a-github-pr-without-publishing),
the terminal reports skipped request numbers and reasons. For example,
`supplied 2 of 3 files, skipped #3 (requires 115969 bytes, 4222 available)`
means the first two files fit. The harness checks files in request order
and skips oversized files without reading or truncating them. Skipped
requests count toward the four-request limit. If no eligible file remains, the run
stops before another model turn. CI evidence and previously requested files
at a new head still require their entire batch to pass validation.

The model can receive up to 4 KiB of eligible file names from changed
directories and their subdirectories. A root edit only adds names at the
root. With a verified render for `overlays/<environment>/<component>`,
the same list can include YAML files in same-named directories under
`base`, `components` and `environments` in the same project.
The harness omits the list when the file allowance is exhausted or
the list would reduce the remaining byte allowance.
Names help the reviewer request callers and inherited configuration in
one batch. A finding still needs evidence from file contents.

### Review after a fix

After a confirmed push, the full plan always sends the complete new
diff. It also checks the last review's supplemental paths against the
new commit. The checkpoint stores paths, identifiers and digests. The
harness reads current Git blobs for every citation. It drops the entire
batch if a path fails validation, the batch exceeds the budget, the
previous head is not the parent, or the changed paths, instructions or
session no longer match. The same checks apply on `resume`.

- By default the same thread receives changed files and references to
  unchanged material in its history. The harness sends the full snapshot
  when references would not shorten the prompt or when the previous
  review recorded context compaction. If it detects compaction during
  a review that relies on those references, it stops before publishing
  the result.
- With `--evidence kubernetes-rendered`, a new thread receives the full
  snapshot and the current contents of the validated files up front.
  CI evidence is collected separately for this head.

Validated files count toward the same four-file and 256 KiB limits.
The reviewer can request other files once within the remaining allowance.
If an essential file is still missing, the reviewer should return
`blocked`. Omitting repeated text never increases the snapshot budget.

### Fix and usage limits

For fixes, a private Git repository supplies one detached worktree. No
user Git configuration, URL rewrites, credential helpers or checkout hooks are
loaded. The pilot refuses local `.codex` configuration at the checkout
root. It probes the native Codex sandbox before handoff and on recovery.
The Fix Session can write in the worktree. The harness checks paths before
staging, validates the staged Git tree and checks the same tree again
before pushing. A separate checkout of that tree runs the approved check.
Deciding which files a fix needs still depends on model judgment. Use
trusted projects and inspect the outcome before merging.

A comment-only run allows one review and zero pushes. The full plan
allows at most two validated pushes and one Review Result per completed
Review Cycle. The second push allows a follow-up fix after re-review.
The limit bounds GitHub writes and the CI runs they can trigger.
After the second push, a third review can pass. Another request for
changes stops the run with `blocked` and preserves the worktree.

Both `run` modes report token usage without a token limit. Each Codex
invocation has a two-minute timeout and can make several model calls.
The timeout and push limit do not cap cost.

`tokens` sums reported input and output across this run's calls. Each
call counts the context it receives, including cached input. The Fix
Session can receive a long development history on each call. Usage from
before the handoff is excluded. For a breakdown, inspect `usage.json`
in the run directory. Skip the `inherited` row and count
`cached_input_tokens` as part of `input_tokens`. Recovery still checks
the saved total against this record before continuing a full run.

Follow [ADR 0004](../../../docs/adr/0004-isolate-pr-loop-fixes-in-a-detached-worktree.md)
and [ADR 0005](../../../docs/adr/0005-separate-judgment-from-authorization.md).

## When a run is blocked

Check the phase first. A passing final review can end in `done` even
after two pushes. A `blocked` run never retries automatically. `resume`
cannot restart it, including runs stopped by an older token limit.

```sh
pr-loop status "$url"
```

1. Read the reason and the last confirmed blockers for the displayed
   head. Follow the Review Result link for details. A stop before the
   first result on a new head can leave no findings for that head.
   `Fix Session reported BLOCKED` means the session finished but could
   not resolve all findings. Its turn and tokens still count. A location
   marked `protected from automatic edits` can be reviewed. If it needs a
   direct edit, make that change outside the harness before starting over.
2. If the output lists a work directory, inspect it before starting over.
   Set `work` to that path and run `git -C "$work" status --short` and
   `git -C "$work" diff HEAD`. An edit can still be untested. A new run
   starts from the current remote head and leaves these files behind.
3. If the same problem persists, address the blocker or improve the
   check. To try another run, inspect the printed `pr-loop run`
   command. It previews the previous options against the current PR
   without publishing. Check the plan before adding `--publish` with
   the digest from that preview. A new run starts with zero pushes.

An outstanding write suppresses the preview command. Verify the remote
result and keep the local state. See [recovery](#recover-a-run).

Keep the blocked output private. Both the original command and single-PR
status (including `--watch`) can show findings, the development session ID
and the check command. The all-PR summary omits these details.

## Recover a run

```sh
"$bin" status "$url"
"$bin" resume "$url"
```

Inspect the state first. A completed `done` run is a local no-op.
For a comment-only run, recovery can only confirm a pending comment and
sample CI. It uses the saved plan, matching rules and GitHub access.
It makes no model call and cannot post again, start a fix or push.

**For a full plan, resume can spend model quota and perform the remaining
approved writes.** It requires the original plan, private session copies,
usage record and worktree. It never replaces missing session history,
resets the push count or resends a pending remote write.

The saved plan selects the evidence policy. Before using an earlier
comparison for a new fix or push, the harness rebuilds it from pinned
inputs and compares its digest with the saved record. An expired artifact
or a different attempt stops the action. After a confirmed push, only
the new head is eligible for evidence.

| Stopped phase | What resume verifies |
| --- | --- |
| `comment-pending` | Exactly one matching Review Result, with the expected author, operation ID, body digest, marker and prior result. |
| `commit-pending` | The original detached worktree contains the clean local commit with the recorded tree, sole parent and message. Only then may the first push proceed. No new commit is created. |
| `push-pending` | The Git ref and PR head both equal the recorded commit. Check the original Review Result on the parent and absence of a competing result on the new head. |
| `waiting-ci` | Verify the new head, parent, previous Review Result and absence of a competing result. Keep the original deadline and token count. |
| Other interruption or conflict | Stop for manual inspection. No model turn, commit, comment or push is replayed automatically. |

During push confirmation, the Git ref, branch API and PR can show the
parent and the pending commit at different times. If the target still
matches and only those two commits appear, the harness retries the reads
after delays of 1, 2 and 4 seconds. It never repeats the push. A different
commit, changed authorization or failed request stops these retries.

If `push-pending` remains after the writer stops, compare `unconfirmed`
with the remote branch and PR head. Once both match, use the
`pr-loop resume` command shown by `pr-loop status "$url"`. The harness
verifies the commit and the Review Results before continuing.

An unavailable session copy or missing receipt can also leave an operation
pending. Restore access or wait for consistent evidence before another
explicit resume. A confirmed refusal or conflict stops the run.
Inspect the PR, remote refs and local commit before resolving an ambiguous
operation. Never delete state just to retry a write.

The per-PR directory is
`${XDG_STATE_HOME:-$HOME/.local/state}/pr-loop/github.com/<repository-id>/<PR-number>/`.
A nonblocking directory lock excludes another writer on the same machine
and state root. Each operation records intent in `state.json` before
dispatch using a temporary file, file sync, atomic rename and directory
sync. No separate database or daemon is needed for harness status.

Each run keeps a private `run-*/` directory. Comment-only runs keep review
data and usage without creating a worktree. After a full plan passes, the
harness saves `done` before removing the clean detached worktree. It
retains Git objects, session histories, usage and model data. A hard stop
can leave a temporary link to the login file. Protect this directory like
the source session. A subsequent approved run archives the previous
snapshot in its original directory. This also works after a stopped
process interrupted preparation, handoff, review, editing or validation.
Inspect any retained work before starting over. A new run cannot overwrite
an outstanding remote operation. Keep all evidence until reconciliation.
Remove only private run data you have verified is no longer needed.
The developer's branch is unchanged. Sync it at a clean boundary with a
fast-forward pull.

## Publication safeguards

- Resolve the [repository](https://docs.github.com/en/rest/repos/repos#get-a-repository),
  [pull request](https://docs.github.com/en/rest/pulls/pulls#get-a-pull-request)
  and [publishing account](https://docs.github.com/en/rest/users/users#get-the-authenticated-user).
  Pin numeric IDs, account logins, branch names, base, head, title and
  description. Reject redirects and forks. Cross-check the PR head against
  the branch API. For fixes, also pin the HTTPS destination, check Git refs
  and reject protected or default head branches and missing push permission.
- Read every [page](https://docs.github.com/en/rest/using-the-rest-api/using-pagination-in-the-rest-api)
  of [top-level conversation comments](https://docs.github.com/en/rest/issues/comments#list-issue-comments).
  Require strictly increasing IDs and reconcile the total with the PR.
  Select the newest trusted final v1 marker for this head. Check its ID,
  author and complete body digest. Treat an existing result as a concurrency
  baseline. Only this run's confirmed blocking findings can start a fix.
- Each completed review needs all [review checks](../../../skills/pr-review-once/review.md)
  and one changed-line label per file. A caller citation must quote an
  added line of production code or a production line from a supplied file.
  Tests can support the explanation. A test-only caller cannot authorize
  a fix. Recommend new tests only for demonstrated gaps in behavioral
  coverage. The harness verifies citations,
  renders the sections, escapes mentions and rejects embedded control
  markers. Missing coverage cannot become a pass. A blocked review retains
  established findings and authorizes no fix. The harness appends two
  final lines to one [create-comment request](https://docs.github.com/en/rest/issues/comments#create-an-issue-comment).

```text
<!-- pr-loop:op=<32 random hexadecimal digits> -->
<!-- pr-review-loop:v1 head=<reviewed SHA> verdict=<verdict> -->
```

- Confirm the complete body and returned ID when known. Excluding this
  result must reproduce the previous Effective Review Result. This detects
  a competing result published just before ours.
- Recheck the target, refs and evidence before writing and afterwards.
  For fixes, commit the checked candidate with the publishing login and GitHub
  noreply address. Use a [normal push](https://git-scm.com/docs/git-push#_push_rules).
  A private [pre-push hook](https://git-scm.com/docs/githooks#_pre_push)
  verifies exactly one advertised old head, new commit and destination.
  This blocks a deleted or rewound branch even when a fast-forward push
  could recreate or advance it. Re-review the entire diff after each push.

GitHub comments and Git ref updates have no shared transaction. The
local lock cannot serialize writers on other hosts. A stale comment may
remain visible, and a change reversed between reads can evade detection.
A detected conflict stops further writes. The harness never force pushes,
edits or deletes previously published results, or undoes another writer's
work.

## Verify the pilot locally

With Git, the installed Codex CLI, `/usr/bin/jq` and the native sandbox,
run the integration suite without paid model tests.

```sh
unset PR_LOOP_MODEL PR_LOOP_SNAPSHOT PR_LOOP_PILOT_SNAPSHOT PR_LOOP_DECISION_MODEL
go vet -tags=codex_integration,replay ./harnesses/pr-loop/...
go test -race -count=1 -tags=codex_integration,replay ./harnesses/pr-loop/...
```

The CLI tests supply synthetic histories and scripted Responses events on
loopback. The test wrapper filters the missing-model-catalog warning for
that provider. Production preserves warnings. These tests verify control
flow, session separation and recovery. They cannot establish model
accuracy, delivery of Rex notifications, or GitHub permissions.

## Replay the full plan locally

This opt-in test consumes model quota. Use a trusted repository whose
contents you can share with the model. Prepare the
[snapshot JSON](guide.md#replay-a-local-pr-snapshot) outside the
repository. Add `spec` with a regular file at the original head. Choose
a different file for the injected change. The base must be an ancestor
of the original head.

```sh
jq '. + {spec:"docs/requirements.md"}' "$case_dir/replay.json" > "$case_dir/pilot.json"
PR_LOOP_PILOT_SNAPSHOT="$case_dir/pilot.json" PR_LOOP_MODEL=gpt-6.3-astra \
  go test -count=1 -timeout 25m -v -tags=replay \
  -run '^TestReplayPublicationModel$' ./harnesses/pr-loop/internal/prloop
```

The test creates one synthetic development handoff and forks it separately
for each run. It uses the installed Codex CLI and production publication
code. A local GitHub fixture supplies the PR metadata and collects comments.
Git transfers use local bare repositories. CI stays simulated. The test
never calls GitHub or uses a real development conversation.

| Input | Acceptance criteria |
| --- | --- |
| Original | One full review and a pass, zero fixes and zero pushes. |
| Injected change | One blocking finding at the chosen line, one scoped repair, one confirmed push and a full review that passes on the new head. |

The private checkout contains the full snapshot. The validator checks the
repaired file against its original digest. The final Git tree must match
the original tree exactly. The harness reports elapsed time, token count
and operations for each run. The handoff's usage is recorded separately.
The printed private directory retains Git objects, comments, model data
and session histories. Keep it private. A pass demonstrates these two
cases only.

## Verify live publication

For a comment-only trial, verify one comment, its author, permalink,
body digest, marker, unchanged head, CI snapshot and zero pushes. Verify
that a completed resume leaves the comment count and token usage unchanged.
For live fix acceptance use a separately authorized disposable PR. Verify the
published author, permalink, v1 marker, one scoped commit, exact push
destination, full review at the new head, separate CI result and unchanged
development checkout. Check interruptions for duplicates. Stop on any
unexpected write, missing evidence or lost work. Keep CI reruns disabled
until [ADR 0002](../../../docs/adr/0002-bound-pr-fix-ci-retries.md) can be enforced
across restarts.
