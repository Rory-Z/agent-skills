# Agent skills and workflow harnesses

| Directory | Start here |
| --- | --- |
| [`skills/`](skills/) | Install standalone skills or run a review in your agent. No Go toolchain is required. |
| [`harnesses/pr-loop/`](harnesses/pr-loop/) | Run the Go CLI for independent PR reviews, automatic fixes and recovery. |
| [`docs/adr/`](docs/adr/) | Read the design decisions shared across the repository. |

Run [`make install`](harnesses/pr-loop/README.md#install) from the repository root
to install `pr-loop` in `~/.local/bin`.

Each skill lives in `skills/<name>/`. Each harness keeps its command,
tests and guides in `harnesses/<name>/`. The root [Go module](go.mod)
and [embedded contracts](contracts.go) let the harnesses use the same
rules as the skills.
