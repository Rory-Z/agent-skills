package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Rory-Z/agent-skills/harnesses/pr-loop/internal/prloop"
)

const usage = `pr-loop review reads GitHub and prints a local report. It never publishes.

  pr-loop review <PR-URL> [--model <model>] [--effort <level>] [--spec <repo-path>] [--merged]
                 [--evidence kubernetes-rendered]
    Terminal progress goes to stderr. The local JSON report goes to stdout.
    The reviewer can request up to four files (256 KiB total) from the reviewed commit in one batch.
  pr-loop run <PR-URL> --comment-only [--model <model>] [--effort <level>] --spec <repo-path>
              [--evidence kubernetes-rendered] [--trusted-reviewer <login>] [--publish <plan-digest>]
  pr-loop run <PR-URL> --from <session-id> [--model <model>] [--effort <level>] --spec <repo-path>
              --check <command> [--notify-dev] [--evidence kubernetes-rendered]
              [--trusted-reviewer <login>] [--publish <plan-digest>]
    Preview by default. Repeat --trusted-reviewer to add reviewers.
    --publish with --comment-only authorizes one Review Result and no fixes or pushes.
    Without --comment-only, --publish can push fixes across the repository to the approved branch.
    --notify-dev queues the final summary in the --from session and can start a model turn.
    review and run read model and effort from ~/.config/pr-loop/config.yaml (or $XDG_CONFIG_HOME/pr-loop/config.yaml).
    Flags override these settings. A model is required. Effort defaults to low. Resume uses the saved plan.
  pr-loop status [<PR-URL>] [--watch]  Read local progress without a GitHub login
  pr-loop resume <PR-URL>             Reconcile and continue the approved run
  pr-loop demo [--codex] [scenario]  Run a local PR with an optional offline Codex CLI
  pr-loop experiment <model> <case> Use real Codex on local data (bug, pass, head-before-push)
  pr-loop status <demo-dir>         Print the last saved snapshot
  pr-loop resume <demo-dir>         Reconcile an interrupted demo comment or push

Scenarios: happy, pass, head-before-commit, head-before-push,
           review-before-commit, review-before-push, scope, crash-after-push,
           crash-after-comment, timeout-after-comment,
           native (requires --codex and a working workspace-write sandbox)
`

func main() {
	args := os.Args[1:]
	var err error
	switch {
	case len(args) == 0 || len(args) == 1 && (args[0] == "-h" || args[0] == "--help") ||
		len(args) == 2 && args[1] == "--help":
		fmt.Print(usage)
		return
	case args[0] == "review" && len(args) >= 2:
		flags := flag.NewFlagSet("review", flag.ExitOnError)
		var model, effort, spec string
		if err = modelFlags(flags, &model, &effort); err != nil {
			break
		}
		flags.Func("spec", "repository-relative file at the PR head", func(path string) error {
			if path == "" {
				return fmt.Errorf("empty spec path")
			}
			spec = path
			return nil
		})
		merged := flags.Bool("merged", false, "review an already merged PR")
		evidence := flags.String("evidence", "", "compare changed inline patches with the kubernetes-rendered CI artifact")
		flags.Parse(args[2:])
		if model == "" || effort == "" || flags.NArg() != 0 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		var progress io.Writer
		if info, statErr := os.Stderr.Stat(); statErr == nil && info.Mode()&os.ModeCharDevice != 0 {
			progress = os.Stderr
		}
		err = prloop.Review(args[1], model, effort, spec, *evidence, *merged, os.Stdout, progress)
	case args[0] == "run" && len(args) >= 2:
		opts := prloop.RunOptions{URL: args[1]}
		flags := flag.NewFlagSet("run", flag.ExitOnError)
		flags.BoolVar(&opts.CommentOnly, "comment-only", false, "publish at most one Review Result, without any fix or push")
		flags.StringVar(&opts.From, "from", "", "development session UUID")
		flags.BoolVar(&opts.NotifyDev, "notify-dev", false, "queue the outcome in the --from session")
		if err = modelFlags(flags, &opts.Model, &opts.Effort); err != nil {
			break
		}
		flags.StringVar(&opts.Spec, "spec", "", "repository-relative Spec at the PR head")
		flags.StringVar(&opts.Evidence, "evidence", "", "verify the kubernetes-rendered CI artifact at each PR head")
		flags.StringVar(&opts.Check, "check", "", "operator-approved check in the sandbox")
		flags.Func("trusted-reviewer", "additional trusted GitHub login", func(s string) error { opts.Trusted = append(opts.Trusted, s); return nil })
		approval := flags.String("publish", "", "digest shown by preview")
		flags.Parse(args[2:])
		if opts.Effort == "" || flags.NArg() != 0 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		err = prloop.Run(opts, *approval, os.Stdout)
	case args[0] == "demo":
		args = args[1:]
		useCodex := len(args) > 0 && args[0] == "--codex"
		if useCodex {
			args = args[1:]
		}
		if len(args) > 1 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		scenario := "happy"
		if len(args) == 1 {
			scenario = args[0]
		}
		err = prloop.Demo(scenario, useCodex, os.Stdout, func() { os.Exit(42) })
	case args[0] == "experiment" && len(args) == 3:
		err = prloop.Experiment(args[1], args[2], os.Stdout)
	case args[0] == "status" && len(args) == 2 && !strings.HasPrefix(args[1], "https://") && !strings.HasPrefix(args[1], "-"):
		var s prloop.State
		s, err = prloop.Status(args[1])
		if err == nil {
			fmt.Println(s)
		}
	case args[0] == "status":
		rest := args[1:]
		watch := len(rest) > 0 && rest[len(rest)-1] == "--watch"
		if watch {
			rest = rest[:len(rest)-1]
		}
		if len(rest) > 1 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		err = prloop.ShowStatus(strings.Join(rest, ""), watch, os.Stdout)
	case args[0] == "resume" && len(args) == 2 && strings.HasPrefix(args[1], "https://"):
		err = prloop.ResumePR(args[1], os.Stdout)
	case args[0] == "resume" && len(args) == 2:
		err = prloop.Resume(args[1], os.Stdout)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pr-loop:", err)
		os.Exit(1)
	}
}
