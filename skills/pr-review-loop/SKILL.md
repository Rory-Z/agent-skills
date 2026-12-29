---
name: pr-review-loop
description: Review a GitHub PR diff from any directory and automatically review new heads after changes are requested. Use for a continuing single-agent review, never to apply fixes.
---

# PR Review Loop

Accept a PR URL, a number with optional `--repo OWNER/REPO`, or no target for the current branch's PR. Accept `--spec <path>` separately.

Run the shared [Review Cycle](../pr-review-once/review.md) in this agent. Resolve the guide relative to the real path of this file and its helper relative to the guide. Do not invoke the one-shot entry point or start other reviewers.

- Keep the resolved PR URL and explicit Spec across cycles, even if the local branch changes. Reuse unchanged repository knowledge. Review the **entire current PR diff** from first principles at each head. Reassess the design, long-term value of tracked assets and distinct behavioral coverage, including tests added during fixes. Apply the shared end-to-end criteria again.
- Form an independent judgment, then recheck earlier Blocking findings against the current code. Accept a refactor that preserves the required guarantees. An earlier suggestion does not obligate the author to add a test or retain a particular implementation.
- On a stale snapshot, discard the result and start over at the same PR URL if still open. Stop on closure, publication failure, `blocked` or `pass`. Report the result URL, reviewed head and verdict after publication.
- Only after publishing `changes-requested`, run [scripts/wait-for-head.sh](scripts/wait-for-head.sh) from this skill with the resolved target.

```bash
scripts/wait-for-head.sh <owner/repo> <pr-number> <REVIEWED_HEAD>
```

Keep the helper in the foreground and the turn open until it exits. Never detach it. If the runner yields, use the longest supported blocking wait on the same session. Avoid extra GitHub reads and unchanged progress messages. The helper polls every ten minutes. On `head<TAB><sha>`, start another Review Cycle. Stop on `closed` or three consecutive read failures.
