---
status: accepted
---

# Separate model judgment from authorization

The PR #4 replay exposed two errors in a proposed resolver. Changing
“pinpoints” to “shows” changed its verdict. An instruction to leave a
migration alone prevented an otherwise valid parser fix.

Use the model for questions that require understanding language. Ask
whether the supplied evidence supports a finding or a proposed course of
action. A model recommendation cannot grant permission, expand scope or
reset a budget.

The harness owns the transition. Check the response structure, cited
sources, current authorization, worktree, refs, Effective Review Result
and remaining budget. Keep deterministic regression checks independent
of the model. Stop when a required check fails.

An ordinary Fix Cycle can proceed under the authority already granted
for the run. When a decision requires renewed human authorization, show
the exact proposal and obtain confirmation separately. Bind confirmation
to the run, proposal and review snapshot. Recheck them immediately before
use. Never infer consent from the proposal, model output or PR text.

[ADR 0001](0001-bound-pr-fix-recovery-epochs.md) remains superseded.
The [PR #4 comparison](../../harnesses/pr-loop/docs/guide.md#separate-judgment-from-permission)
simulates this distinction. It adds no recovery command or mandatory
interview to the current workflow.
