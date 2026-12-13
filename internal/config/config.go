package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// DefaultSkillDest is the standard relative skill directory inside a target project.
const DefaultSkillDest = ".agents/skills"

// DefaultRunnerAuto selects the currently active runner (or sole available runner).
const DefaultRunnerAuto = "auto"

// Config represents ~/.config/hof/config.yaml.
type Config struct {
	DefaultRunner string               `yaml:"default_runner,omitempty"`
	StoreDir      string               `yaml:"store_dir,omitempty"`
	PluginsDir    string               `yaml:"plugins_dir,omitempty"`
	RegistryRepo  string               `yaml:"registry_repo,omitempty"`
	Skills        SkillsConfig         `yaml:"skills,omitempty"`
	Agents        map[string]AgentSpec `yaml:"agents,omitempty"`
}

// SkillsConfig defines the master skills directory, relative destination
// directories inside each target project, and default ignored skills.
type SkillsConfig struct {
	Source string   `yaml:"source,omitempty"`
	Dests  []string `yaml:"dests,omitempty"`
	Ignore []string `yaml:"ignore,omitempty"`
}

// Enabled reports whether a master skills source directory is configured.
func (s SkillsConfig) Enabled() bool {
	return strings.TrimSpace(s.Source) != ""
}

// EffectiveDests returns cleaned relative destination paths inside a target project,
// defaulting to [".agents/skills"].
func (s SkillsConfig) EffectiveDests() ([]string, error) {
	if len(s.Dests) == 0 {
		return []string{DefaultSkillDest}, nil
	}
	seen := make(map[string]bool, len(s.Dests))
	out := make([]string, 0, len(s.Dests))
	for _, raw := range s.Dests {
		d := filepath.Clean(strings.TrimSpace(raw))
		if d == "" || d == "." {
			continue
		}
		if filepath.IsAbs(d) || d == ".." || strings.HasPrefix(d, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("skills.dests entry %q must be a relative path inside the target project", raw)
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return []string{DefaultSkillDest}, nil
	}
	return out, nil
}

// AgentSpec defines a CLI coding agent passed to terminal runner plugins and `manual`.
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

// Resolved contains the effective configuration and paths.
type Resolved struct {
	ConfigPath    string
	WritablePath  string
	DefaultRunner string
	StoreDir      string
	PluginsDir    string
	RegistryRepo  string
	Skills        SkillsConfig
	Agents        map[string]AgentSpec
}

// DefaultRegistryRepo is the official GitHub repo hosting `runners/<name>/hof-runner-<name>`.
const DefaultRegistryRepo = "ramory-l/hof"

// Resolve loads configuration in priority order:
//  1. -c / --config flag
//  2. $HOF_CONFIG
//  3. $XDG_CONFIG_HOME/hof/config.yaml (default ~/.config/hof/config.yaml)
//
// A missing default config file is not an error; sensible defaults are used.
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

	writablePath := cfgPath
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

	defaultRunner := firstNonEmpty(getenv("HOF_DEFAULT_RUNNER"), raw.DefaultRunner, DefaultRunnerAuto)

	storeDir := firstNonEmpty(getenv("HOF_STORE_DIR"), raw.StoreDir)
	if storeDir == "" {
		storeDir = filepath.Join(tempDir, "hof")
	} else {
		storeDir = ExpandPath(storeDir, homeDir, getenv)
	}

	pluginsDir := firstNonEmpty(getenv("HOF_PLUGINS_DIR"), raw.PluginsDir)
	if pluginsDir == "" {
		pluginsDir = DefaultPluginsDir(homeDir, getenv)
	} else {
		pluginsDir = ExpandPath(pluginsDir, homeDir, getenv)
	}

	registryRepo := firstNonEmpty(getenv("HOF_REGISTRY_REPO"), raw.RegistryRepo, DefaultRegistryRepo)

	skillsCfg := raw.Skills
	if envSrc := strings.TrimSpace(getenv("HOF_SKILLS_SOURCE")); envSrc != "" {
		skillsCfg.Source = envSrc
	}
	if strings.TrimSpace(skillsCfg.Source) != "" {
		skillsCfg.Source = ExpandPath(skillsCfg.Source, homeDir, getenv)
	}
	if _, err := skillsCfg.EffectiveDests(); err != nil {
		return Resolved{}, err
	}

	cleanIgnore := make([]string, 0, len(skillsCfg.Ignore))
	for _, s := range skillsCfg.Ignore {
		if t := strings.TrimSpace(s); t != "" {
			cleanIgnore = append(cleanIgnore, t)
		}
	}
	skillsCfg.Ignore = cleanIgnore

	agents := make(map[string]AgentSpec, len(raw.Agents))
	for k, v := range raw.Agents {
		if strings.TrimSpace(v.Binary) != "" {
			v.Binary = ExpandPath(v.Binary, homeDir, getenv)
		}
		agents[strings.TrimSpace(k)] = v
	}

	return Resolved{
		ConfigPath:    cfgPath,
		WritablePath:  writablePath,
		DefaultRunner: defaultRunner,
		StoreDir:      filepath.Clean(storeDir),
		PluginsDir:    filepath.Clean(pluginsDir),
		RegistryRepo:  registryRepo,
		Skills:        skillsCfg,
		Agents:        agents,
	}, nil
}

// SetDefaultRunner persists default_runner in path, creating the file and parent
// directories if needed while preserving existing config fields.
func SetDefaultRunner(path, runnerName string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config path is empty")
	}
	runnerName = strings.TrimSpace(runnerName)
	if runnerName == "" {
		return errors.New("runner name is required")
	}

	var doc yaml.Node
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("parse existing config %s: %w", path, err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read config %s: %w", path, err)
	}

	if doc.Kind == 0 {
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode, Tag: "!!map"},
			},
		}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("config %s root must be a YAML mapping", path)
	}

	updated := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "default_runner" {
			root.Content[i+1].Kind = yaml.ScalarNode
			root.Content[i+1].Tag = "!!str"
			root.Content[i+1].Value = runnerName
			updated = true
			break
		}
	}
	if !updated {
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "default_runner"}
		valNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: runnerName}
		root.Content = append([]*yaml.Node{keyNode, valNode}, root.Content...)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return os.WriteFile(path, out, 0o644)
}

// DefaultConfigPath returns $XDG_CONFIG_HOME/hof/config.yaml or ~/.config/hof/config.yaml.
func DefaultConfigPath(homeDir string, getenv func(string) string) string {
	return filepath.Join(defaultConfigDir(homeDir, getenv), "config.yaml")
}

// DefaultPluginsDir returns $XDG_CONFIG_HOME/hof/plugins or ~/.config/hof/plugins.
func DefaultPluginsDir(homeDir string, getenv func(string) string) string {
	return filepath.Join(defaultConfigDir(homeDir, getenv), "plugins")
}

func defaultConfigDir(homeDir string, getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	base := strings.TrimSpace(getenv("XDG_CONFIG_HOME"))
	if base != "" {
		base = ExpandPath(base, homeDir, getenv)
		return filepath.Join(base, "hof")
	}
	if homeDir == "" {
		return ""
	}
	return filepath.Join(homeDir, ".config", "hof")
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
