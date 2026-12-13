package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ramory-l/hof/internal/config"
)

// TargetReport summarizes the state or actions performed on one skill target.
type TargetReport struct {
	Name      string   `json:"name"`
	Dir       string   `json:"dir"`
	Enabled   bool     `json:"enabled"`
	Linked    []string `json:"linked,omitempty"`
	OK        []string `json:"ok,omitempty"`
	Missing   []string `json:"missing,omitempty"`
	Pruned    []string `json:"pruned,omitempty"`
	Stale     []string `json:"stale,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
}

// Report is the aggregate result of Sync, Status, or Clean.
type Report struct {
	Source  string         `json:"source"`
	Skills  []string       `json:"skills"`
	DryRun  bool           `json:"dry_run,omitempty"`
	Targets []TargetReport `json:"targets"`
}

// Options tunes Sync, Status, and Clean.
type Options struct {
	TargetFilter string
	DryRun       bool
}

// DiscoverSourceSkills returns the sorted names of valid skills (<source>/<name>/SKILL.md).
func DiscoverSourceSkills(sourceDir string) ([]string, error) {
	if strings.TrimSpace(sourceDir) == "" {
		return nil, errors.New("skills.source is not configured")
	}
	info, err := os.Stat(sourceDir)
	if err != nil {
		return nil, fmt.Errorf("skills.source %s: %w", sourceDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("skills.source %s is not a directory", sourceDir)
	}

	entries, err := os.ReadDir(sourceDir)
	if err != nil {
		return nil, fmt.Errorf("read skills.source %s: %w", sourceDir, err)
	}

	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		skillFile := filepath.Join(sourceDir, name, "SKILL.md")
		st, err := os.Stat(skillFile)
		if err != nil || st.IsDir() {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// Sync ensures every enabled target directory contains symlinks for all skills
// in cfg.Source and prunes stale managed symlinks that no longer exist in cfg.Source.
// Unmanaged files, directories, and third-party symlinks are never overwritten or deleted.
func Sync(cfg config.SkillsConfig, opts Options) (Report, error) {
	sourceAbs, sourceCanon, err := resolveSource(cfg.Source)
	if err != nil {
		return Report{}, err
	}
	skillNames, err := DiscoverSourceSkills(sourceAbs)
	if err != nil {
		return Report{}, err
	}
	skillSet := makeSet(skillNames)

	targets, err := selectTargets(cfg.Targets, opts.TargetFilter, false)
	if err != nil {
		return Report{}, err
	}

	rep := Report{
		Source:  sourceAbs,
		Skills:  skillNames,
		DryRun:  opts.DryRun,
		Targets: make([]TargetReport, 0, len(targets)),
	}

	for _, target := range targets {
		tr := TargetReport{
			Name:    target.Name,
			Dir:     target.Dir,
			Enabled: target.IsEnabled(),
		}
		if !target.IsEnabled() && opts.TargetFilter == "" {
			rep.Targets = append(rep.Targets, tr)
			continue
		}

		if !opts.DryRun {
			if err := os.MkdirAll(target.Dir, 0o755); err != nil {
				return Report{}, fmt.Errorf("create target dir %s: %w", target.Dir, err)
			}
		}

		// 1. Link or verify every source skill.
		for _, name := range skillNames {
			wantSrc := filepath.Join(sourceAbs, name)
			wantCanon := filepath.Join(sourceCanon, name)
			dst := filepath.Join(target.Dir, name)

			fi, err := os.Lstat(dst)
			if errors.Is(err, os.ErrNotExist) {
				if !opts.DryRun {
					if err := os.Symlink(wantSrc, dst); err != nil {
						return Report{}, fmt.Errorf("symlink %s -> %s: %w", dst, wantSrc, err)
					}
				}
				tr.Linked = append(tr.Linked, name)
				continue
			}
			if err != nil {
				return Report{}, fmt.Errorf("lstat %s: %w", dst, err)
			}

			if fi.Mode()&os.ModeSymlink == 0 {
				tr.Conflicts = append(tr.Conflicts, name)
				continue
			}

			resolved, err := resolveSymlinkTarget(dst)
			if err != nil {
				tr.Conflicts = append(tr.Conflicts, name)
				continue
			}
			if resolved == wantCanon {
				tr.OK = append(tr.OK, name)
				continue
			}
			if isUnderDir(resolved, sourceCanon) {
				if !opts.DryRun {
					if err := os.Remove(dst); err != nil {
						return Report{}, fmt.Errorf("replace symlink %s: %w", dst, err)
					}
					if err := os.Symlink(wantSrc, dst); err != nil {
						return Report{}, fmt.Errorf("symlink %s -> %s: %w", dst, wantSrc, err)
					}
				}
				tr.Linked = append(tr.Linked, name)
				continue
			}
			tr.Conflicts = append(tr.Conflicts, name)
		}

		// 2. Prune stale managed symlinks pointing into sourceCanon.
		entries, err := os.ReadDir(target.Dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Report{}, fmt.Errorf("read target dir %s: %w", target.Dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if skillSet[name] {
				continue
			}
			dst := filepath.Join(target.Dir, name)
			fi, err := os.Lstat(dst)
			if err != nil || fi.Mode()&os.ModeSymlink == 0 {
				continue
			}
			resolved, err := resolveSymlinkTarget(dst)
			if err != nil {
				continue
			}
			if isUnderDir(resolved, sourceCanon) {
				if !opts.DryRun {
					if err := os.Remove(dst); err != nil {
						return Report{}, fmt.Errorf("prune stale symlink %s: %w", dst, err)
					}
				}
				tr.Pruned = append(tr.Pruned, name)
			}
		}

		sort.Strings(tr.Linked)
		sort.Strings(tr.OK)
		sort.Strings(tr.Pruned)
		sort.Strings(tr.Conflicts)
		rep.Targets = append(rep.Targets, tr)
	}

	return rep, nil
}

// Status inspects all configured targets without modifying the filesystem.
func Status(cfg config.SkillsConfig, opts Options) (Report, error) {
	sourceAbs, sourceCanon, err := resolveSource(cfg.Source)
	if err != nil {
		return Report{}, err
	}
	skillNames, err := DiscoverSourceSkills(sourceAbs)
	if err != nil {
		return Report{}, err
	}
	skillSet := makeSet(skillNames)

	targets, err := selectTargets(cfg.Targets, opts.TargetFilter, true)
	if err != nil {
		return Report{}, err
	}

	rep := Report{
		Source:  sourceAbs,
		Skills:  skillNames,
		Targets: make([]TargetReport, 0, len(targets)),
	}

	for _, target := range targets {
		tr := TargetReport{
			Name:    target.Name,
			Dir:     target.Dir,
			Enabled: target.IsEnabled(),
		}

		for _, name := range skillNames {
			wantCanon := filepath.Join(sourceCanon, name)
			dst := filepath.Join(target.Dir, name)
			fi, err := os.Lstat(dst)
			if errors.Is(err, os.ErrNotExist) {
				tr.Missing = append(tr.Missing, name)
				continue
			}
			if err != nil || fi.Mode()&os.ModeSymlink == 0 {
				tr.Conflicts = append(tr.Conflicts, name)
				continue
			}
			resolved, err := resolveSymlinkTarget(dst)
			if err != nil {
				tr.Conflicts = append(tr.Conflicts, name)
				continue
			}
			if resolved == wantCanon {
				tr.OK = append(tr.OK, name)
			} else if isUnderDir(resolved, sourceCanon) {
				tr.Stale = append(tr.Stale, name)
			} else {
				tr.Conflicts = append(tr.Conflicts, name)
			}
		}

		entries, err := os.ReadDir(target.Dir)
		if err == nil {
			for _, entry := range entries {
				name := entry.Name()
				if skillSet[name] {
					continue
				}
				dst := filepath.Join(target.Dir, name)
				fi, err := os.Lstat(dst)
				if err != nil || fi.Mode()&os.ModeSymlink == 0 {
					continue
				}
				resolved, err := resolveSymlinkTarget(dst)
				if err == nil && isUnderDir(resolved, sourceCanon) {
					tr.Stale = append(tr.Stale, name)
				}
			}
		}

		sort.Strings(tr.OK)
		sort.Strings(tr.Missing)
		sort.Strings(tr.Stale)
		sort.Strings(tr.Conflicts)
		rep.Targets = append(rep.Targets, tr)
	}

	return rep, nil
}

// Clean removes all symlinks managed by hof (pointing under cfg.Source) from
// the selected targets (including disabled targets when explicitly filtered).
func Clean(cfg config.SkillsConfig, opts Options) (Report, error) {
	sourceAbs, sourceCanon, err := resolveSource(cfg.Source)
	if err != nil {
		return Report{}, err
	}

	targets, err := selectTargets(cfg.Targets, opts.TargetFilter, true)
	if err != nil {
		return Report{}, err
	}

	rep := Report{
		Source:  sourceAbs,
		DryRun:  opts.DryRun,
		Targets: make([]TargetReport, 0, len(targets)),
	}

	for _, target := range targets {
		tr := TargetReport{
			Name:    target.Name,
			Dir:     target.Dir,
			Enabled: target.IsEnabled(),
		}

		entries, err := os.ReadDir(target.Dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				rep.Targets = append(rep.Targets, tr)
				continue
			}
			return Report{}, fmt.Errorf("read target dir %s: %w", target.Dir, err)
		}

		for _, entry := range entries {
			dst := filepath.Join(target.Dir, entry.Name())
			fi, err := os.Lstat(dst)
			if err != nil || fi.Mode()&os.ModeSymlink == 0 {
				continue
			}
			resolved, err := resolveSymlinkTarget(dst)
			if err != nil {
				continue
			}
			if isUnderDir(resolved, sourceCanon) {
				if !opts.DryRun {
					if err := os.Remove(dst); err != nil {
						return Report{}, fmt.Errorf("remove managed symlink %s: %w", dst, err)
					}
				}
				tr.Pruned = append(tr.Pruned, entry.Name())
			}
		}

		sort.Strings(tr.Pruned)
		rep.Targets = append(rep.Targets, tr)
	}

	return rep, nil
}

func resolveSource(source string) (abs string, canon string, err error) {
	if strings.TrimSpace(source) == "" {
		return "", "", errors.New("skills.source is not configured")
	}
	abs, err = filepath.Abs(source)
	if err != nil {
		return "", "", fmt.Errorf("resolve skills.source %s: %w", source, err)
	}
	canon = canonicalPath(abs)
	return abs, canon, nil
}

func selectTargets(all []config.SkillTarget, filter string, includeDisabled bool) ([]config.SkillTarget, error) {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		if includeDisabled {
			return all, nil
		}
		var out []config.SkillTarget
		for _, t := range all {
			if t.Dir != "" {
				out = append(out, t)
			}
		}
		return out, nil
	}
	for _, t := range all {
		if t.Name == filter {
			return []config.SkillTarget{t}, nil
		}
	}
	return nil, fmt.Errorf("unknown skills target %q", filter)
}

func resolveSymlinkTarget(linkPath string) (string, error) {
	raw, err := os.Readlink(linkPath)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(filepath.Dir(linkPath), raw)
	}
	return canonicalPath(filepath.Clean(raw)), nil
}

// canonicalPath resolves symlinks on the longest existing ancestor so even
// dangling symlinks canonicalize cleanly across macOS /var -> /private/var.
func canonicalPath(p string) string {
	clean := filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return real
	}
	// Walk upward until an ancestor exists.
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{real}, tail...)
			return filepath.Join(parts...)
		}
	}
}

func isUnderDir(candidate, dir string) bool {
	rel, err := filepath.Rel(dir, candidate)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func makeSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, item := range items {
		m[item] = true
	}
	return m
}
