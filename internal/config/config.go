package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config represents ~/.config/hof/config.yaml.
type Config struct {
	StoreDir string                `yaml:"store_dir"`
	Skills   SkillsConfig          `yaml:"skills"`
	Runners  map[string]RunnerSpec `yaml:"runners"`
	Agents   map[string]AgentSpec  `yaml:"agents"`
}

// SkillsConfig defines the single universal symlink-based skill distribution:
// source/<skill> -> target.Dir/<skill>.
type SkillsConfig struct {
	Source           string        `yaml:"source"`
	AutoSyncOnLaunch *bool         `yaml:"auto_sync_on_launch"`
	Targets          []SkillTarget `yaml:"targets"`
}

// SkillTarget describes one directory where skills from Source are symlinked.
type SkillTarget struct {
	Name    string `yaml:"name"`
	Dir     string `yaml:"dir"`
	Enabled *bool  `yaml:"enabled"`
}

// IsEnabled returns true unless explicitly disabled.
func (t SkillTarget) IsEnabled() bool {
	if t.Enabled == nil {
		return true
	}
	return *t.Enabled
}

// ShouldAutoSyncOnLaunch returns true by default when both Source and at least
// one enabled Target are configured, unless explicitly set to false.
func (s SkillsConfig) ShouldAutoSyncOnLaunch() bool {
	if s.AutoSyncOnLaunch != nil {
		return *s.AutoSyncOnLaunch
	}
	if strings.TrimSpace(s.Source) == "" {
		return false
	}
	for _, t := range s.Targets {
		if t.IsEnabled() && strings.TrimSpace(t.Dir) != "" {
			return true
		}
	}
	return false
}

// RunnerSpec defines a custom launch runner in config.yaml.
type RunnerSpec struct {
	Description string `yaml:"description"`
	Detect      string `yaml:"detect"`
	Launch      string `yaml:"launch"`
}

// AgentSpec defines or overrides a CLI coding agent used by terminal runners.
type AgentSpec struct {
	Binary string   `yaml:"binary"`
	Args   []string `yaml:"args"`
}

// Options controls config resolution (injectable for tests).
type Options struct {
	FlagConfig string
	HomeDir    string
	TempDir    string
	Getenv     func(string) string
}

// Resolved contains the effective configuration and the path it was loaded from.
type Resolved struct {
	ConfigPath string
	StoreDir   string
	Skills     SkillsConfig
	Runners    map[string]RunnerSpec
	Agents     map[string]AgentSpec
}

// Resolve loads configuration in priority order:
//  1. -c / --config flag
//  2. $HOF_CONFIG
//  3. $XDG_CONFIG_HOME/hof/config.yaml (default ~/.config/hof/config.yaml)
//
// A missing default config file is not an error; built-in defaults are used.
// An explicitly specified missing config path returns an error.
func Resolve(opts Options) (Resolved, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	homeDir := opts.HomeDir
	if homeDir == "" {
		var err error
		homeDir, err = os.UserHomeDir()
		if err != nil {
			homeDir = getenv("HOME")
		}
	}

	tempDir := opts.TempDir
	if tempDir == "" {
		tempDir = os.TempDir()
	}

	explicit := false
	cfgPath := ""
	switch {
	case strings.TrimSpace(opts.FlagConfig) != "":
		cfgPath = ExpandPath(opts.FlagConfig, homeDir, getenv)
		explicit = true
	case strings.TrimSpace(getenv("HOF_CONFIG")) != "":
		cfgPath = ExpandPath(getenv("HOF_CONFIG"), homeDir, getenv)
		explicit = true
	default:
		cfgPath = DefaultConfigPath(homeDir, getenv)
	}

	var raw Config
	if cfgPath != "" {
		data, err := os.ReadFile(cfgPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && !explicit {
				cfgPath = ""
			} else {
				return Resolved{}, fmt.Errorf("read config %s: %w", cfgPath, err)
			}
		} else {
			if err := yaml.Unmarshal(data, &raw); err != nil {
				return Resolved{}, fmt.Errorf("parse config %s: %w", cfgPath, err)
			}
		}
	}

	storeDir := firstNonEmpty(getenv("HOF_STORE_DIR"), raw.StoreDir)
	if storeDir == "" {
		storeDir = filepath.Join(tempDir, "hof")
	} else {
		storeDir = ExpandPath(storeDir, homeDir, getenv)
	}

	skillsCfg := raw.Skills
	if envSrc := strings.TrimSpace(getenv("HOF_SKILLS_SOURCE")); envSrc != "" {
		skillsCfg.Source = envSrc
	}
	if strings.TrimSpace(skillsCfg.Source) != "" {
		skillsCfg.Source = ExpandPath(skillsCfg.Source, homeDir, getenv)
	}

	targets := make([]SkillTarget, 0, len(skillsCfg.Targets))
	for _, t := range skillsCfg.Targets {
		t.Name = strings.TrimSpace(t.Name)
		if strings.TrimSpace(t.Dir) != "" {
			t.Dir = ExpandPath(t.Dir, homeDir, getenv)
		}
		if t.Name == "" && t.Dir != "" {
			t.Name = filepath.Base(t.Dir)
		}
		targets = append(targets, t)
	}
	skillsCfg.Targets = targets

	runners := make(map[string]RunnerSpec, len(raw.Runners))
	for k, v := range raw.Runners {
		runners[strings.TrimSpace(k)] = v
	}

	agents := make(map[string]AgentSpec, len(raw.Agents))
	for k, v := range raw.Agents {
		if strings.TrimSpace(v.Binary) != "" {
			v.Binary = ExpandPath(v.Binary, homeDir, getenv)
		}
		agents[strings.TrimSpace(k)] = v
	}

	return Resolved{
		ConfigPath: cfgPath,
		StoreDir:   filepath.Clean(storeDir),
		Skills:     skillsCfg,
		Runners:    runners,
		Agents:     agents,
	}, nil
}

// DefaultConfigPath returns $XDG_CONFIG_HOME/hof/config.yaml or ~/.config/hof/config.yaml.
func DefaultConfigPath(homeDir string, getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	base := strings.TrimSpace(getenv("XDG_CONFIG_HOME"))
	if base != "" {
		base = ExpandPath(base, homeDir, getenv)
		return filepath.Join(base, "hof", "config.yaml")
	}
	if homeDir == "" {
		return ""
	}
	return filepath.Join(homeDir, ".config", "hof", "config.yaml")
}

// ExpandPath expands leading ~ and $ENV_VAR references, cleaning the result.
func ExpandPath(p, homeDir string, getenv func(string) string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if getenv != nil {
		p = os.Expand(p, getenv)
	}
	if homeDir != "" {
		if p == "~" {
			p = homeDir
		} else if strings.HasPrefix(p, "~/") {
			p = filepath.Join(homeDir, p[2:])
		}
	}
	return filepath.Clean(p)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
