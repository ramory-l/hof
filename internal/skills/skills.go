package skills

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ramory-l/hof/internal/config"
)

const markerFileName = ".hof-managed"

// MountOptions configures mounting skills into a target project directory.
type MountOptions struct {
	Ignore   []string
	Only     []string
	StateDir string
	DryRun   bool
}

// UnmountOptions configures removing hof-mounted skills from a target directory.
type UnmountOptions struct {
	StateDir string
	DryRun   bool
}

// MountReport summarizes what Mount placed (or would place) into targetDir.
type MountReport struct {
	Source          string   `json:"source"`
	TargetDir       string   `json:"target_dir"`
	Dests           []string `json:"dests"`
	DryRun          bool     `json:"dry_run,omitempty"`
	Mounted         []string `json:"mounted,omitempty"`
	Ignored         []string `json:"ignored,omitempty"`
	Removed         []string `json:"removed,omitempty"`
	SkippedExisting []string `json:"skipped_existing,omitempty"`
	GitExcludePath  string   `json:"git_exclude_path,omitempty"`
}

// UnmountReport summarizes what Unmount removed (or would remove) from targetDir.
type UnmountReport struct {
	TargetDir      string   `json:"target_dir"`
	DryRun         bool     `json:"dry_run,omitempty"`
	Removed        []string `json:"removed,omitempty"`
	GitExcludePath string   `json:"git_exclude_path,omitempty"`
}

// MountRecord persists active mounted directories in StateDir/mounts.json.
type MountRecord struct {
	TargetDir string    `json:"target_dir"`
	Source    string    `json:"source"`
	Dests     []string  `json:"dests"`
	Skills    []string  `json:"skills"`
	MountedAt time.Time `json:"mounted_at"`
}

// DiscoverSourceSkills returns sorted skill directory names containing SKILL.md.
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

// FilterSkills computes the effective mounted and ignored skill lists.
// When only is non-empty, it selects only those skills (ignoring cfgIgnore,
// while still respecting explicit flagIgnore). Otherwise it takes all skills
// minus cfgIgnore minus flagIgnore.
func FilterSkills(all, cfgIgnore, flagIgnore, only []string) (selected, ignored []string, err error) {
	allSet := makeSet(all)

	if len(only) > 0 {
		onlySet := make(map[string]bool, len(only))
		for _, n := range only {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			if !allSet[n] {
				return nil, nil, fmt.Errorf("unknown skill %q in --only (available: %s)", n, strings.Join(all, ", "))
			}
			onlySet[n] = true
		}
		flagIgnoreSet := makeSet(flagIgnore)
		for _, n := range all {
			if onlySet[n] && !flagIgnoreSet[n] {
				selected = append(selected, n)
			} else {
				ignored = append(ignored, n)
			}
		}
		return selected, ignored, nil
	}

	ignoreSet := makeSet(cfgIgnore)
	for _, n := range flagIgnore {
		if t := strings.TrimSpace(n); t != "" {
			ignoreSet[t] = true
		}
	}
	for _, n := range all {
		if ignoreSet[n] {
			ignored = append(ignored, n)
		} else {
			selected = append(selected, n)
		}
	}
	return selected, ignored, nil
}

// Mount materializes filtered skills from cfg.Source into <targetDir>/<dest>/<skill>/
// as managed directories (hardlinking files where possible with copy fallback),
// marks each with .hof-managed, and hides them in git info/exclude.
// Existing unmanaged project skills are never overwritten or deleted.
func Mount(cfg config.SkillsConfig, targetDir string, opts MountOptions) (MountReport, error) {
	if !cfg.Enabled() {
		return MountReport{}, errors.New("skills.source is not configured")
	}
	sourceAbs, err := filepath.Abs(cfg.Source)
	if err != nil {
		return MountReport{}, fmt.Errorf("resolve skills.source %s: %w", cfg.Source, err)
	}
	targetAbs, err := filepath.Abs(targetDir)
	if err != nil {
		return MountReport{}, fmt.Errorf("resolve target dir %s: %w", targetDir, err)
	}
	st, err := os.Stat(targetAbs)
	if err != nil || !st.IsDir() {
		return MountReport{}, fmt.Errorf("target dir %s is not an existing directory", targetAbs)
	}

	dests, err := cfg.EffectiveDests()
	if err != nil {
		return MountReport{}, err
	}

	allSkills, err := DiscoverSourceSkills(sourceAbs)
	if err != nil {
		return MountReport{}, err
	}
	selected, ignored, err := FilterSkills(allSkills, cfg.Ignore, opts.Ignore, opts.Only)
	if err != nil {
		return MountReport{}, err
	}
	selectedSet := makeSet(selected)

	rep := MountReport{
		Source:    sourceAbs,
		TargetDir: targetAbs,
		Dests:     dests,
		DryRun:    opts.DryRun,
		Ignored:   ignored,
	}

	mountedSet := make(map[string]bool)
	removedSet := make(map[string]bool)
	skippedSet := make(map[string]bool)
	var excludePatterns []string

	for _, dest := range dests {
		destRoot := filepath.Join(targetAbs, dest)
		if !opts.DryRun && len(selected) > 0 {
			if err := os.MkdirAll(destRoot, 0o755); err != nil {
				return MountReport{}, fmt.Errorf("create %s: %w", destRoot, err)
			}
		}

		// 1. Remove any previously hof-mounted skills no longer selected.
		if entries, err := os.ReadDir(destRoot); err == nil {
			for _, entry := range entries {
				name := entry.Name()
				if selectedSet[name] {
					continue
				}
				candidate := filepath.Join(destRoot, name)
				if isManagedDir(candidate) {
					if !opts.DryRun {
						if err := os.RemoveAll(candidate); err != nil {
							return MountReport{}, fmt.Errorf("remove stale mounted skill %s: %w", candidate, err)
						}
					}
					removedSet[name] = true
				}
			}
		}

		// 2. Materialize selected skills.
		for _, name := range selected {
			dstDir := filepath.Join(destRoot, name)
			if _, err := os.Lstat(dstDir); err == nil {
				if !isManagedDir(dstDir) {
					skippedSet[name] = true
					continue
				}
				if !opts.DryRun {
					if err := os.RemoveAll(dstDir); err != nil {
						return MountReport{}, fmt.Errorf("replace mounted skill %s: %w", dstDir, err)
					}
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return MountReport{}, fmt.Errorf("stat %s: %w", dstDir, err)
			}

			if !opts.DryRun {
				srcDir := filepath.Join(sourceAbs, name)
				if err := materializeSkillDir(srcDir, dstDir); err != nil {
					return MountReport{}, fmt.Errorf("mount skill %s -> %s: %w", name, dstDir, err)
				}
				if err := writeMarker(dstDir, srcDir); err != nil {
					return MountReport{}, fmt.Errorf("write marker in %s: %w", dstDir, err)
				}
			}
			mountedSet[name] = true
			excludePatterns = append(excludePatterns, filepath.ToSlash(filepath.Join(dest, name))+"/")
		}

		if !opts.DryRun {
			pruneEmptyDestAncestors(targetAbs, dest)
		}
	}

	rep.Mounted = sortedKeys(mountedSet)
	rep.Removed = sortedKeys(removedSet)
	rep.SkippedExisting = sortedKeys(skippedSet)
	sort.Strings(excludePatterns)

	if excludePath := resolveGitExcludePath(targetAbs); excludePath != "" {
		rep.GitExcludePath = excludePath
		if !opts.DryRun {
			if err := setGitExcludeBlock(excludePath, canonicalPath(targetAbs), excludePatterns); err != nil {
				return MountReport{}, err
			}
		}
	}

	if !opts.DryRun && strings.TrimSpace(opts.StateDir) != "" {
		if len(rep.Mounted) > 0 {
			_ = upsertMountRecord(opts.StateDir, MountRecord{
				TargetDir: canonicalPath(targetAbs),
				Source:    sourceAbs,
				Dests:     dests,
				Skills:    rep.Mounted,
				MountedAt: time.Now().Truncate(time.Second),
			})
		} else {
			_ = deleteMountRecord(opts.StateDir, canonicalPath(targetAbs))
		}
	}

	return rep, nil
}

// Unmount removes all hof-mounted skills from targetDir and removes hof's
// managed block from git info/exclude without touching project-owned skills.
func Unmount(cfg config.SkillsConfig, targetDir string, opts UnmountOptions) (UnmountReport, error) {
	targetAbs, err := filepath.Abs(targetDir)
	if err != nil {
		return UnmountReport{}, fmt.Errorf("resolve target dir %s: %w", targetDir, err)
	}

	dests, err := cfg.EffectiveDests()
	if err != nil {
		return UnmountReport{}, err
	}

	rep := UnmountReport{
		TargetDir: targetAbs,
		DryRun:    opts.DryRun,
	}

	removedSet := make(map[string]bool)
	for _, dest := range dests {
		destRoot := filepath.Join(targetAbs, dest)
		entries, err := os.ReadDir(destRoot)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return UnmountReport{}, fmt.Errorf("read %s: %w", destRoot, err)
		}
		for _, entry := range entries {
			candidate := filepath.Join(destRoot, entry.Name())
			if !isManagedDir(candidate) {
				continue
			}
			if !opts.DryRun {
				if err := os.RemoveAll(candidate); err != nil {
					return UnmountReport{}, fmt.Errorf("remove mounted skill %s: %w", candidate, err)
				}
			}
			removedSet[entry.Name()] = true
		}
		if !opts.DryRun {
			pruneEmptyDestAncestors(targetAbs, dest)
		}
	}
	rep.Removed = sortedKeys(removedSet)

	if excludePath := resolveGitExcludePath(targetAbs); excludePath != "" {
		rep.GitExcludePath = excludePath
		if !opts.DryRun {
			if err := setGitExcludeBlock(excludePath, canonicalPath(targetAbs), nil); err != nil {
				return UnmountReport{}, err
			}
		}
	}

	if !opts.DryRun && strings.TrimSpace(opts.StateDir) != "" {
		_ = deleteMountRecord(opts.StateDir, canonicalPath(targetAbs))
	}

	return rep, nil
}

// MountedIn returns the sorted names of skills currently mounted by hof in targetDir.
func MountedIn(cfg config.SkillsConfig, targetDir string) []string {
	dests, err := cfg.EffectiveDests()
	if err != nil {
		return nil
	}
	targetAbs, err := filepath.Abs(targetDir)
	if err != nil {
		return nil
	}
	found := make(map[string]bool)
	for _, dest := range dests {
		destRoot := filepath.Join(targetAbs, dest)
		entries, err := os.ReadDir(destRoot)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if isManagedDir(filepath.Join(destRoot, entry.Name())) {
				found[entry.Name()] = true
			}
		}
	}
	return sortedKeys(found)
}

// ListMounts loads tracked active mounts from stateDir/mounts.json.
func ListMounts(stateDir string) ([]MountRecord, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, nil
	}
	records, err := loadMountRecords(stateDir)
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].MountedAt.After(records[j].MountedAt)
	})
	return records, nil
}

// UnmountAll removes hof-mounted skills from every tracked directory in stateDir.
func UnmountAll(cfg config.SkillsConfig, stateDir string, dryRun bool) ([]UnmountReport, error) {
	records, err := ListMounts(stateDir)
	if err != nil {
		return nil, err
	}
	reports := make([]UnmountReport, 0, len(records))
	for _, rec := range records {
		if _, err := os.Stat(rec.TargetDir); errors.Is(err, os.ErrNotExist) {
			if !dryRun {
				_ = deleteMountRecord(stateDir, rec.TargetDir)
			}
			continue
		}
		localCfg := cfg
		if len(rec.Dests) > 0 {
			localCfg.Dests = rec.Dests
		}
		rep, err := Unmount(localCfg, rec.TargetDir, UnmountOptions{
			StateDir: stateDir,
			DryRun:   dryRun,
		})
		if err != nil {
			return nil, err
		}
		reports = append(reports, rep)
	}
	return reports, nil
}

// materializeSkillDir copies srcDir into dstDir as real directories with
// hardlinked regular files (falling back to byte copy across filesystems).
func materializeSkillDir(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		base := filepath.Base(path)
		if rel != "." && (base == ".git" || base == ".DS_Store") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		targetPath := dstDir
		if rel != "." {
			targetPath = filepath.Join(dstDir, rel)
		}

		// Follow symlinks inside the skill tree so BB sees regular files/dirs.
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return os.MkdirAll(targetPath, 0o755)
		}

		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return err
		}

		// Try hardlink first (zero extra bytes, instant even for large CLI binaries).
		realSrc := path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			realSrc = resolved
		}
		if err := os.Link(realSrc, targetPath); err == nil {
			return nil
		}
		return copyFile(realSrc, targetPath, info.Mode().Perm())
	})
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeMarker(skillDir, sourceDir string) error {
	content := fmt.Sprintf("managed-by: hof\nsource: %s\nmounted_at: %s\n", sourceDir, time.Now().UTC().Format(time.RFC3339))
	return os.WriteFile(filepath.Join(skillDir, markerFileName), []byte(content), 0o644)
}

func isManagedDir(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, markerFileName))
	return err == nil && !st.IsDir()
}

func pruneEmptyDestAncestors(targetRoot, relDest string) {
	cur := filepath.Join(targetRoot, relDest)
	cleanRoot := filepath.Clean(targetRoot)
	for {
		curClean := filepath.Clean(cur)
		if curClean == cleanRoot || !strings.HasPrefix(curClean, cleanRoot+string(filepath.Separator)) {
			return
		}
		entries, err := os.ReadDir(curClean)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(curClean); err != nil {
			return
		}
		cur = filepath.Dir(curClean)
	}
}

func resolveGitExcludePath(targetDir string) string {
	cmd := exec.Command("git", "-C", targetDir, "rev-parse", "--git-path", "info/exclude")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(targetDir, p)
	}
	return filepath.Clean(p)
}

func setGitExcludeBlock(excludePath, key string, patterns []string) error {
	startMarker := fmt.Sprintf("# >>> hof managed skills (%s) >>>", key)
	endMarker := fmt.Sprintf("# <<< hof managed skills (%s) <<<", key)

	var existing string
	if data, err := os.ReadFile(excludePath); err == nil {
		existing = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read git exclude %s: %w", excludePath, err)
	}

	cleaned := stripBlock(existing, startMarker, endMarker)
	if len(patterns) == 0 {
		if cleaned == existing {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(excludePath, []byte(cleaned), 0o644)
	}

	var b strings.Builder
	trimmed := strings.TrimRight(cleaned, "\n")
	if trimmed != "" {
		b.WriteString(trimmed)
		b.WriteString("\n\n")
	}
	b.WriteString(startMarker)
	b.WriteByte('\n')
	for _, p := range patterns {
		b.WriteString(p)
		b.WriteByte('\n')
	}
	b.WriteString(endMarker)
	b.WriteByte('\n')

	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(excludePath, []byte(b.String()), 0o644)
}

func stripBlock(text, startMarker, endMarker string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	inBlock := false
	for _, line := range lines {
		if strings.TrimSpace(line) == startMarker {
			inBlock = true
			continue
		}
		if inBlock {
			if strings.TrimSpace(line) == endMarker {
				inBlock = false
			}
			continue
		}
		out = append(out, line)
	}
	res := strings.TrimRight(strings.Join(out, "\n"), "\n")
	if res == "" {
		return ""
	}
	return res + "\n"
}

func mountsFilePath(stateDir string) string {
	return filepath.Join(stateDir, "mounts.json")
}

func loadMountRecords(stateDir string) ([]MountRecord, error) {
	data, err := os.ReadFile(mountsFilePath(stateDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var records []MountRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, err
	}
	return records, nil
}

func saveMountRecords(stateDir string, records []MountRecord) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(mountsFilePath(stateDir), append(data, '\n'), 0o600)
}

func upsertMountRecord(stateDir string, rec MountRecord) error {
	records, err := loadMountRecords(stateDir)
	if err != nil {
		records = nil
	}
	updated := false
	for i := range records {
		if records[i].TargetDir == rec.TargetDir {
			records[i] = rec
			updated = true
			break
		}
	}
	if !updated {
		records = append(records, rec)
	}
	return saveMountRecords(stateDir, records)
}

func deleteMountRecord(stateDir, targetCanon string) error {
	records, err := loadMountRecords(stateDir)
	if err != nil {
		return err
	}
	filtered := records[:0]
	for _, r := range records {
		if r.TargetDir != targetCanon {
			filtered = append(filtered, r)
		}
	}
	return saveMountRecords(stateDir, filtered)
}

func canonicalPath(p string) string {
	clean := filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return real
	}
	return clean
}

func makeSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, item := range items {
		if t := strings.TrimSpace(item); t != "" {
			m[t] = true
		}
	}
	return m
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
