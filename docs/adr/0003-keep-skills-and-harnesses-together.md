---
status: accepted
---

# Keep skills and workflow harnesses in one repository

Keep the existing skill directories under `skills/` so the installed symbolic
links continue to work. A change to the contract between a skill and a
harness can ship with its tests in one pull request. Running a standalone
skill does not require building a harness.

Keep each harness in `harnesses/<name>/`, including its command, private
packages, tests and documentation. For example,
[`pr-loop`](../../harnesses/pr-loop/) owns its authorization rules and
stop conditions. Extract shared code only when another harness needs it.

Use one Go module at the repository root. The root
[`contracts.go`](../../contracts.go) embeds the review and fix rules
directly from `skills/`. Go embed patterns cannot reach a parent directory.
This keeps one copy of each rule and lets the binary run outside the
checkout.
