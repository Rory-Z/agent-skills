package prloop

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// The CLI can also accept a thread name. This harness only accepts explicit
// UUIDs, including on recovery. Never select a conversation by recency.
var threadID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// A permitted config file can still contain a literal API key.
var apiKeyPattern = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{32,}\b`)

type codexCLI struct {
	bin, root, endpoint, effort string
	live                        *experiment
}

const DefaultEffort = "low"
const codexTurnTimeout = 2 * time.Minute

func codexCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	// Some installations launch the native CLI via a Node wrapper.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd
}

func validateModel(model, effort string) error {
	if !modelName.MatchString(model) {
		return errors.New("set --model or model in config.yaml to a Codex model name")
	}
	switch effort {
	case "", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		return nil
	default:
		return errors.New("invalid Codex reasoning effort in --effort or config.yaml")
	}
}

func (c codexCLI) exec(id string, prompt []byte, role string) (string, string, error) {
	fork := prompt == nil
	if (fork || id != "") && !threadID.MatchString(id) {
		return "", "", errors.New("missing or invalid Codex thread ID")
	}
	if c.live != nil && apiKeyPattern.Match(prompt) {
		return "", "", errors.New("refusing model input containing a possible API key")
	}
	home, work := filepath.Join(c.root, "codex"), fixture(c.root).dev()
	sandbox := "read-only"
	switch role {
	case "fix", "native", "probe":
		work = fixture(c.root).work()
		sandbox = "workspace-write"
	case "review":
		home, work = filepath.Join(c.root, "review-codex"), filepath.Join(c.root, "review")
	}
	args := []string{
		"exec", "--json", "--sandbox", sandbox, "--ignore-user-config",
		"-c", "approval_policy=\"never\"",
		"-c", "model_provider=\"offline\"", "-c", "model=\"test-model\"",
		"-c", "web_search=\"disabled\"",
		"-c", fmt.Sprintf("model_providers.offline={name=\"offline\",base_url=%q,wire_api=\"responses\"}", c.endpoint+"/v1"),
	}
	timeout := 20 * time.Second
	effort := cmp.Or(c.effort, DefaultEffort)
	if c.live != nil {
		timeout = codexTurnTimeout
		args = []string{"exec", "--json", "--ignore-user-config", "--ignore-rules", "-c", "approval_policy=\"never\"",
			"-c", "default_permissions=\"trial\"", "-c", c.live.permissions(work, role == "fix")}
		if !fork {
			args = append(args, "--web-search", "disabled", "--model", c.live.model, "--effort", effort)
		}
		if role == "review" || role == "fix" {
			args = append(args, "--disable", "apps", "--disable", "plugins", "--disable", "multi_agent", "--disable", "memories")
		}
		if role == "fix" {
			// Zsh uses TMPPREFIX for here-documents even when TMPDIR is set.
			args = append(args, "-c", fmt.Sprintf("shell_environment_policy.set={TMPDIR=%q,TMPPREFIX=%q}", work, filepath.Join(work, "zsh")))
		}
		if role == "review" {
			args = append(args, "--disable", "shell_tool",
				"--output-schema", filepath.Join(c.root, "review.schema.json"))
		}
	}
	if role == "review" {
		args = append(args, "--skip-git-repo-check")
	}
	switch {
	case fork:
		args = append(args, "fork", id)
	case id != "":
		args = append(args, "resume", id, "-")
	default:
		args = append(args, "--no-subagents", "--no-read-memories", "-")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := codexCommand(ctx, c.bin, args...)
	cmd.Dir = work
	cmd.Env = []string{
		"HOME=" + home, "CODEX_HOME=" + home, "XDG_RUNTIME_DIR=" + home,
		"PATH=" + filepath.Dir(c.bin) + ":/usr/bin:/bin", "SHELL=/bin/bash", "LANG=C.UTF-8",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL=file",
	}
	if c.live == nil || fork {
		cmd.Env = append(cmd.Env, "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost")
	} else {
		link := filepath.Join(home, "auth.json")
		if err := os.Symlink(c.live.auth, link); err != nil {
			return "", "", err
		}
		defer os.Remove(link)
		for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"} {
			if v, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+v)
			}
		}
	}
	if !fork {
		cmd.Stdin = bytes.NewReader(prompt)
	}
	start := time.Now()
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", "", fmt.Errorf("Codex CLI: %w", ctx.Err())
	}
	if err != nil {
		// Do not write the prompt or a subprocess's stderr to the run record.
		return "", "", fmt.Errorf("Codex CLI failed for thread %q: %w", id, err)
	}
	if c.live != nil && !fork {
		stats := turnStats{Role: role, Model: c.live.model, Effort: effort, Milliseconds: time.Since(start).Milliseconds()}
		if role == "review" && id != "" {
			stats.Role = "re-review"
		}
		thread, message, turnErr := parseTurn(out, id, false, role == "fix", &stats)
		if turnErr != nil && thread == "" {
			return "", "", turnErr
		}
		if err := stats.measure(home, thread, c.live.turns); err != nil {
			return "", "", errors.Join(turnErr, err)
		}
		c.live.turns = append(c.live.turns, stats)
		return thread, message, errors.Join(turnErr, saveJSON(c.root, "usage.json", c.live.turns))
	}
	return parseTurn(out, id, fork, role == "native", nil)
}

func parseTurn(out []byte, id string, fork, fix bool, stats *turnStats) (string, string, error) {
	var thread, message string
	var started, done, toolSeen bool
	var toolErr error
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var e struct {
			Type   string
			Thread string `json:"thread_id"`
			Usage  *tokenUsage
			Item   struct {
				Type, Text, Severity, Status, Phase, Tool string
				ExitCode                                  *int `json:"exit_code"`
			}
		}
		if err := dec.Decode(&e); err == io.EOF {
			break
		} else if err != nil {
			return "", "", errors.New("invalid Codex JSON event")
		}
		switch e.Type {
		case "thread.started":
			if thread != "" || !threadID.MatchString(e.Thread) ||
				(fork && e.Thread == id) || (!fork && id != "" && e.Thread != id) {
				return "", "", errors.New("unexpected Codex thread ID")
			}
			thread = e.Thread
		case "turn.started":
			if fork || started || thread == "" {
				return "", "", errors.New("unexpected Codex turn")
			}
			started = true
		case "item.completed":
			if stats == nil && e.Item.Type == "error" && e.Item.Severity == "warning" {
				continue // The synthetic provider has no model metadata.
			}
			if !started || done || message != "" {
				return "", "", errors.New("unexpected Codex output item")
			}
			if stats != nil {
				switch e.Item.Type {
				case "agent_message":
					if e.Item.Phase == "commentary" {
						continue
					}
					if e.Item.Phase != "" && e.Item.Phase != "final_answer" {
						return "", "", errors.New("unknown Codex message phase")
					}
				case "tool_call":
					if fix && (e.Item.Tool == "exec" || e.Item.Tool == "apply_patch") && (e.Item.Status == "" || e.Item.Status == "completed") {
						continue
					}
				case "file_change":
					if !fix {
						return "", "", errors.New("unexpected Codex edit")
					}
					if e.Item.Status != "completed" {
						toolErr = errors.New("Codex edit failed")
					}
					stats.Edits++
					toolSeen = true
					continue
				}
			}
			if e.Item.Type == "command_execution" {
				if !fix || (stats == nil && toolSeen) {
					return "", "", errors.New("unexpected Codex command")
				}
				// A failed tool always blocks publication. Finish parsing so a
				// completed turn still contributes its actual model usage.
				if e.Item.Status != "completed" || e.Item.ExitCode == nil || *e.Item.ExitCode != 0 {
					toolErr = errors.New("Codex fix command failed or was denied by the sandbox")
				}
				if stats != nil {
					stats.Commands++
				}
				toolSeen = true
				continue
			}
			if e.Item.Type != "agent_message" || e.Item.Text == "" {
				return "", "", errors.New("unexpected Codex output item")
			}
			message = e.Item.Text
		case "turn.completed":
			if !started || done || message == "" {
				return "", "", errors.New("incomplete Codex turn")
			}
			if stats != nil {
				if e.Usage == nil || !e.Usage.valid() {
					return "", "", errors.New("missing or invalid Codex usage")
				}
				stats.tokenUsage = *e.Usage
			}
			done = true
		case "error", "turn.failed":
			return "", "", errors.New("Codex turn failed")
		}
	}
	if thread == "" || (!fork && !done) {
		return "", "", errors.New("missing Codex thread or completed turn")
	}
	if toolErr != nil {
		return thread, "", toolErr
	}
	if fix {
		// A refusal may precede any tool use. Keep its explanation private.
		first, _, _ := strings.Cut(strings.TrimSpace(message), "\n")
		if stats != nil && strings.TrimSpace(first) == "BLOCKED" {
			return thread, "BLOCKED", nil
		}
		if !toolSeen {
			return thread, "", errors.New("Fix Session completed without a command, edit or BLOCKED response")
		}
	}
	return thread, message, nil
}

func openCLI(f fixture, resume bool) (codexCLI, error) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		return codexCLI{}, err
	}
	dir, err := filepath.Abs(string(f))
	if err != nil {
		return codexCLI{}, err
	}
	for _, name := range []string{"codex", "review-codex", "review"} {
		path := filepath.Join(dir, name)
		if resume {
			info, err := os.Lstat(path)
			if err != nil || !info.IsDir() {
				return codexCLI{}, fmt.Errorf("missing isolated Codex home or working directory %s; cannot resume", name)
			}
		} else if err := os.Mkdir(path, 0700); err != nil {
			return codexCLI{}, err
		}
	}
	return codexCLI{bin: bin, root: dir}, nil
}
