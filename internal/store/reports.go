package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Report status constants.
const (
	ReportStatusDone    = "done"
	ReportStatusBlocked = "blocked"
)

// ValidateReportStatus normalizes and validates a report status value.
func ValidateReportStatus(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case ReportStatusDone, ReportStatusBlocked:
		return s, nil
	default:
		return "", fmt.Errorf("invalid report status %q (expected done or blocked)", raw)
	}
}

// LaunchRecord persists launch-time runtime metadata in store_dir/launches/<handoff-id>.json.
type LaunchRecord struct {
	HandoffID         string     `json:"handoff_id"`
	HandoffFile       string     `json:"handoff_file,omitempty"`
	Title             string     `json:"title,omitempty"`
	Runner            string     `json:"runner"`
	TargetDir         string     `json:"target_dir"`
	WorkDir           string     `json:"work_dir"`
	EphemeralWorktree bool       `json:"ephemeral_worktree,omitempty"`
	MountedSkillsDir  string     `json:"mounted_skills_dir,omitempty"`
	Parent            *ParentRef `json:"parent,omitempty"`
	ReportMode        string     `json:"report_mode,omitempty"`
	Ref               string     `json:"ref,omitempty"`
	Session           string     `json:"session,omitempty"`
	ThreadID          string     `json:"thread_id,omitempty"`
	LaunchedAt        time.Time  `json:"launched_at"`
}

// ReportMeta stores structured report metadata in YAML frontmatter.
type ReportMeta struct {
	ID              string     `yaml:"id" json:"id"`
	HandoffID       string     `yaml:"handoff_id" json:"handoff_id"`
	Title           string     `yaml:"title,omitempty" json:"title,omitempty"`
	CreatedAt       time.Time  `yaml:"created_at" json:"created_at"`
	Status          string     `yaml:"status" json:"status"`
	Summary         string     `yaml:"summary,omitempty" json:"summary,omitempty"`
	WorkDir         string     `yaml:"work_dir,omitempty" json:"work_dir,omitempty"`
	Parent          *ParentRef `yaml:"parent,omitempty" json:"parent,omitempty"`
	Delivered       bool       `yaml:"delivered" json:"delivered"`
	DeliveryRunner  string     `yaml:"delivery_runner,omitempty" json:"delivery_runner,omitempty"`
	DeliveryMethod  string     `yaml:"delivery_method,omitempty" json:"delivery_method,omitempty"`
	DeliveryReason  string     `yaml:"delivery_reason,omitempty" json:"delivery_reason,omitempty"`
	UnmountedSkills []string   `yaml:"unmounted_skills,omitempty" json:"unmounted_skills,omitempty"`
}

// Report represents a persisted child-to-parent handoff report.
type Report struct {
	ReportMeta
	File string `json:"file"`
	Body string `json:"body,omitempty"`
}

// SaveReportInput holds parameters for persisting a new report.
type SaveReportInput struct {
	HandoffID       string
	Title           string
	Status          string
	Summary         string
	Body            string
	WorkDir         string
	Parent          *ParentRef
	Delivered       bool
	DeliveryRunner  string
	DeliveryMethod  string
	DeliveryReason  string
	UnmountedSkills []string
	Now             time.Time
}

func launchesDir(storeDir string) string {
	return filepath.Join(storeDir, "launches")
}

func reportsDir(storeDir string) string {
	return filepath.Join(storeDir, "reports")
}

func launchFilePath(storeDir, handoffID string) string {
	safe := strings.ReplaceAll(strings.TrimSpace(handoffID), string(filepath.Separator), "_")
	safe = strings.ReplaceAll(safe, "..", "_")
	return filepath.Join(launchesDir(storeDir), safe+".json")
}

// SaveLaunch writes a launch record sidecar for rec.HandoffID.
func SaveLaunch(storeDir string, rec LaunchRecord) error {
	if strings.TrimSpace(storeDir) == "" {
		return errors.New("store_dir is empty")
	}
	if strings.TrimSpace(rec.HandoffID) == "" {
		return errors.New("handoff_id is empty")
	}
	if rec.LaunchedAt.IsZero() {
		rec.LaunchedAt = time.Now().Truncate(time.Second)
	}
	dir := launchesDir(storeDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create launches dir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal launch record: %w", err)
	}
	p := launchFilePath(storeDir, rec.HandoffID)
	return os.WriteFile(p, append(data, '\n'), 0o600)
}

// LoadLaunch loads the persisted launch record for handoffID.
func LoadLaunch(storeDir, handoffID string) (LaunchRecord, error) {
	if strings.TrimSpace(storeDir) == "" || strings.TrimSpace(handoffID) == "" {
		return LaunchRecord{}, os.ErrNotExist
	}
	data, err := os.ReadFile(launchFilePath(storeDir, handoffID))
	if err != nil {
		return LaunchRecord{}, err
	}
	var rec LaunchRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return LaunchRecord{}, fmt.Errorf("parse launch record %s: %w", handoffID, err)
	}
	return rec, nil
}

// ListLaunches returns all launch records in storeDir sorted newest-first.
func ListLaunches(storeDir string) ([]LaunchRecord, error) {
	entries, err := os.ReadDir(launchesDir(storeDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read launches dir: %w", err)
	}
	var out []LaunchRecord
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(launchesDir(storeDir), entry.Name()))
		if err != nil {
			continue
		}
		var rec LaunchRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LaunchedAt.Equal(out[j].LaunchedAt) {
			return out[i].LaunchedAt.After(out[j].LaunchedAt)
		}
		return out[i].HandoffID > out[j].HandoffID
	})
	return out, nil
}

// ResolveHandoffForDir finds the newest handoff ID matching dir (exact match or subdirectory),
// checking persisted launch records first (matching work_dir or target_dir) and falling back
// to saved handoff documents matching target_dir.
func ResolveHandoffForDir(storeDir, dir string) (string, *LaunchRecord, error) {
	if strings.TrimSpace(dir) == "" {
		return "", nil, errors.New("directory is empty")
	}
	want := canonicalPath(dir)

	launches, err := ListLaunches(storeDir)
	if err != nil {
		return "", nil, err
	}
	// Pass 1: exact match on launch work_dir or target_dir (newest first).
	for i := range launches {
		rec := launches[i]
		if pathMatchesExact(want, rec.WorkDir) || pathMatchesExact(want, rec.TargetDir) {
			return rec.HandoffID, &rec, nil
		}
	}
	// Pass 2: dir is inside launch work_dir or target_dir (newest first).
	for i := range launches {
		rec := launches[i]
		if pathWithin(want, rec.WorkDir) || pathWithin(want, rec.TargetDir) {
			return rec.HandoffID, &rec, nil
		}
	}

	// Pass 3: fall back to saved handoff documents matching target_dir.
	docs, err := List(storeDir, 0)
	if err != nil {
		return "", nil, err
	}
	for _, d := range docs {
		if pathMatchesExact(want, d.TargetDir) {
			return d.ID, nil, nil
		}
	}
	for _, d := range docs {
		if pathWithin(want, d.TargetDir) {
			return d.ID, nil, nil
		}
	}

	return "", nil, fmt.Errorf("no handoff found matching directory %s (pass --id <handoff-id>)", want)
}

// PreviewReport builds a Report matching SaveReport's ID, path, and summary logic without writing to disk.
func PreviewReport(storeDir string, in SaveReportInput) (Report, error) {
	return buildReport(storeDir, in, false)
}

// SaveReport persists a report Markdown file with YAML frontmatter under storeDir/reports/.
func SaveReport(storeDir string, in SaveReportInput) (Report, error) {
	return buildReport(storeDir, in, true)
}

func buildReport(storeDir string, in SaveReportInput, persist bool) (Report, error) {
	if strings.TrimSpace(storeDir) == "" {
		return Report{}, errors.New("store_dir is empty")
	}
	status, err := ValidateReportStatus(in.Status)
	if err != nil {
		return Report{}, err
	}
	handoffID := strings.TrimSpace(in.HandoffID)
	if handoffID == "" {
		return Report{}, errors.New("handoff_id is required")
	}

	dir := reportsDir(storeDir)
	if persist {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return Report{}, fmt.Errorf("create reports dir %s: %w", dir, err)
		}
	}

	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}

	slug := slugify(handoffID)
	if slug == "" {
		slug = "handoff"
	}
	baseID := fmt.Sprintf("%s-%s-%s", now.Format("20060102-150405"), slug, status)

	var parent *ParentRef
	if in.Parent.Valid() {
		parent = &ParentRef{
			Runner: strings.TrimSpace(in.Parent.Runner),
			Target: in.Parent.Target,
		}
	}

	body := strings.TrimLeft(in.Body, "\r\n")
	summary := strings.TrimSpace(in.Summary)
	if body == "" && summary != "" {
		body = summary + "\n"
	}
	if summary == "" && body != "" {
		summary = firstSummaryLine(body)
	}

	rep := Report{
		ReportMeta: ReportMeta{
			ID:              baseID,
			HandoffID:       handoffID,
			Title:           strings.TrimSpace(in.Title),
			CreatedAt:       now.Truncate(time.Second),
			Status:          status,
			Summary:         summary,
			WorkDir:         strings.TrimSpace(in.WorkDir),
			Parent:          parent,
			Delivered:       in.Delivered,
			DeliveryRunner:  strings.TrimSpace(in.DeliveryRunner),
			DeliveryMethod:  strings.TrimSpace(in.DeliveryMethod),
			DeliveryReason:  strings.TrimSpace(in.DeliveryReason),
			UnmountedSkills: in.UnmountedSkills,
		},
		File: filepath.Join(dir, baseID+".md"),
		Body: body,
	}

	if !persist {
		for i := 2; i < 1000; i++ {
			if _, err := os.Stat(rep.File); errors.Is(err, os.ErrNotExist) {
				break
			}
			rep.ID = fmt.Sprintf("%s-%d", baseID, i)
			rep.File = filepath.Join(dir, rep.ID+".md")
		}
		return rep, nil
	}

	for i := 1; i < 1000; i++ {
		if i > 1 {
			rep.ID = fmt.Sprintf("%s-%d", baseID, i)
			rep.File = filepath.Join(dir, rep.ID+".md")
		}
		payload, err := marshalReportFile(rep)
		if err != nil {
			return Report{}, err
		}
		f, err := os.OpenFile(rep.File, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return Report{}, fmt.Errorf("create report file %s: %w", rep.File, err)
		}
		_, writeErr := f.Write(payload)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(rep.File)
			return Report{}, fmt.Errorf("write report file %s: %w", rep.File, writeErr)
		}
		if closeErr != nil {
			return Report{}, fmt.Errorf("close report file %s: %w", rep.File, closeErr)
		}
		return rep, nil
	}
	return Report{}, fmt.Errorf("failed to allocate unique report file for %s", baseID)
}

// UpdateReport rewrites an existing persisted report file with updated metadata/body.
func UpdateReport(rep Report) error {
	if strings.TrimSpace(rep.File) == "" {
		return errors.New("report file path is empty")
	}
	payload, err := marshalReportFile(rep)
	if err != nil {
		return err
	}
	if err := os.WriteFile(rep.File, payload, 0o600); err != nil {
		return fmt.Errorf("write report file %s: %w", rep.File, err)
	}
	return nil
}

func marshalReportFile(rep Report) ([]byte, error) {
	fmBytes, err := yaml.Marshal(rep.ReportMeta)
	if err != nil {
		return nil, fmt.Errorf("marshal report frontmatter: %w", err)
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fmBytes)
	buf.WriteString("---\n\n")
	body := strings.TrimLeft(rep.Body, "\r\n")
	buf.WriteString(body)
	if body != "" && !strings.HasSuffix(body, "\n") {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// LoadReport reads a persisted report file from path.
func LoadReport(path string) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, fmt.Errorf("read report %q: %w", path, err)
	}
	abs, absErr := filepath.Abs(path)
	if absErr != nil {
		abs = path
	}
	meta, body := splitReportFrontmatter(string(data))
	if meta.ID == "" {
		meta.ID = strings.TrimSuffix(filepath.Base(abs), ".md")
	}
	if meta.CreatedAt.IsZero() {
		if st, err := os.Stat(abs); err == nil {
			meta.CreatedAt = st.ModTime()
		}
	}
	return Report{
		ReportMeta: meta,
		File:       abs,
		Body:       body,
	}, nil
}

// ListReports returns saved reports in storeDir/reports/ sorted newest-first.
// When handoffID is non-empty, only reports linked to that handoff are returned.
func ListReports(storeDir, handoffID string, limit int) ([]Report, error) {
	entries, err := os.ReadDir(reportsDir(storeDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read reports dir: %w", err)
	}
	filterID := strings.TrimSpace(handoffID)
	var out []Report
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		rep, err := LoadReport(filepath.Join(reportsDir(storeDir), entry.Name()))
		if err != nil {
			continue
		}
		if filterID != "" && rep.HandoffID != filterID {
			continue
		}
		rep.Body = ""
		out = append(out, rep)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func cleanReports(storeDir string, olderThan time.Duration, cutoff time.Time, dryRun bool) ([]string, error) {
	dir := reportsDir(storeDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read reports dir %s: %w", dir, err)
	}
	var removed []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		rep, err := LoadReport(fullPath)
		if err != nil {
			continue
		}
		if olderThan == 0 || rep.CreatedAt.Before(cutoff) {
			if !dryRun {
				if err := os.Remove(fullPath); err != nil {
					return nil, fmt.Errorf("remove %s: %w", fullPath, err)
				}
			}
			removed = append(removed, fullPath)
		}
	}
	return removed, nil
}

func cleanLaunches(storeDir string, olderThan time.Duration, cutoff time.Time, dryRun bool) ([]string, error) {
	dir := launchesDir(storeDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read launches dir %s: %w", dir, err)
	}
	var removed []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var rec LaunchRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			continue
		}
		ts := rec.LaunchedAt
		if ts.IsZero() {
			if st, err := os.Stat(fullPath); err == nil {
				ts = st.ModTime()
			}
		}
		if olderThan == 0 || ts.Before(cutoff) {
			if !dryRun {
				if err := os.Remove(fullPath); err != nil {
					return nil, fmt.Errorf("remove %s: %w", fullPath, err)
				}
			}
			removed = append(removed, fullPath)
		}
	}
	return removed, nil
}

func splitReportFrontmatter(content string) (ReportMeta, string) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return ReportMeta{}, content
	}
	rest := normalized[len("---\n"):]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			idx = len(rest) - len("\n---")
		} else {
			return ReportMeta{}, content
		}
	}
	fmRaw := rest[:idx]
	var meta ReportMeta
	if err := yaml.Unmarshal([]byte(fmRaw), &meta); err != nil {
		return ReportMeta{}, content
	}
	after := rest[idx+len("\n---"):]
	after = strings.TrimLeft(after, "\n")
	return meta, after
}

func firstSummaryLine(body string) string {
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(strings.TrimLeft(line, "#-* "))
		if t != "" {
			runes := []rune(t)
			if len(runes) > 160 {
				return string(runes[:157]) + "..."
			}
			return t
		}
	}
	return ""
}

func canonicalPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(p)
}

func pathMatchesExact(wantCanon, candidate string) bool {
	if strings.TrimSpace(candidate) == "" {
		return false
	}
	return canonicalPath(candidate) == wantCanon
}

func pathWithin(wantCanon, root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	rootCanon := canonicalPath(root)
	if wantCanon == rootCanon {
		return true
	}
	return strings.HasPrefix(wantCanon, rootCanon+string(filepath.Separator))
}
