---
status: accepted
---

# Keep skills and workflow harnesses in one repository

Keep the existing skill directories under `skills/` so the installed symbolic
links continue to work. A change to the contract between a skill and a
harness can ship with its tests in one pull request. Running a standalone
skill does not require building a harness.

Use one Go module at the repository root. Give each harness its own command
under `cmd/` and keep workflow decisions and tests under `internal/`.
The first command is `pr-loop`. Extract shared integrations when another
harness needs the same behavior. Each harness owns its authorization rules
and stop conditions.
