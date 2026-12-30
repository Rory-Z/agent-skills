package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Rory-Z/agent-skills/harnesses/pr-loop/internal/prloop"
	"go.yaml.in/yaml/v4"
)

// Only review and run read user defaults. A saved plan owns its settings on resume.
func modelFlags(flags *flag.FlagSet, model, effort *string) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("expected an absolute user config directory")
	}
	path := filepath.Join(dir, "pr-loop", "config.yaml")
	cfg := struct {
		Model  string `yaml:"model"`
		Effort string `yaml:"effort"`
	}{Effort: prloop.DefaultEffort}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := yaml.Load(data, &cfg, yaml.WithKnownFields()); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	flags.StringVar(model, "model", cfg.Model, "Codex model")
	flags.StringVar(effort, "effort", cfg.Effort, "Codex reasoning effort")
	return nil
}
