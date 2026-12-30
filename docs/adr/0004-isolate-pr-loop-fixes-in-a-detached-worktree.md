---
status: accepted
---

# Isolate pr-loop fixes in a detached worktree

Give each run one detached Git worktree at the remote PR head. Fork the
development session once into this directory and resume it for subsequent
fixes. Keep review independent. The developer keeps their original checkout,
index and branch. Uncommitted changes do not travel with the conversation.

Let the Fix Session edit and test with Codex's native `workspace-write`
sandbox. The harness inspects the resulting changes, validates the fix and
owns commits, pushes and review publication. Do not build a patch engine or
a second sandbox. Worktrees share Git metadata. This separation relies on
workflow rules and the configured sandbox. Stop on a sandbox failure.

For GitHub publication, create the worktree from a private Git repository.
It shares no Git metadata with the developer's checkout. Use a native
Codex permission profile limited to the worktree, with Git metadata
denied. The harness runs the authorized check in a second directory
populated from the exact staged tree.

Use fast-forward pulls only at clean boundaries. Recheck the remote head
and Effective Review Result before committing and pushing. If either changes
during a fix, retain the worktree and stop. Reconcile an uncertain push
before any synchronization. Remove only a clean, verified worktree after a
successful run. Leave synchronization of the developer's branch to the
developer.
