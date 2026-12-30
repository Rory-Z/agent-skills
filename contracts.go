// Package agentskills embeds the repository's PR contracts in pr-loop.
package agentskills

import _ "embed"

//go:embed skills/pr-review-once/review.md
var Review string

//go:embed skills/pr-fix-loop/SKILL.md
var Fix string
