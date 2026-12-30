---
name: pr-review-once
description: Review a GitHub PR diff once from any directory, publish one SHA-bound Review Result, and stop. Use for a single-agent review without automatic re-review or fixes.
---

# PR Review Once

Run one [Review Cycle](review.md) in the current agent. Resolve the guide and its helper relative to this skill, regardless of the working directory.

Derive the required behavior from first principles. Apply the guide's design, maintenance and end-to-end test criteria to the entire diff, including documentation and test-only changes. Report concrete simplifications without editing the PR.

Accept a PR URL, a number with optional `--repo OWNER/REPO`, or no target for the current branch's PR. Accept `--spec <path>` separately.

On a stale snapshot, report the change and stop without publishing or restarting. After publication, report the result URL, reviewed head and verdict, then stop even on `changes-requested`. Do not wait for commits or apply fixes.
