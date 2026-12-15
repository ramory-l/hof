package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Report mode constants controlling how a child session should report back.
const (
	ReportModeBrief    = "brief"
	ReportModeDetailed = "detailed"
	ReportModeNone     = "none"
)

// ParentRef identifies the parent runner session that created or launched a handoff.
type ParentRef struct {
	Runner string         `yaml:"runner" json:"runner"`
	Target map[string]any `yaml:"target,omitempty" json:"target,omitempty"`
}

// Valid reports whether ParentRef specifies a non-empty runner ID.
func (p *ParentRef) Valid() bool {
	return p != nil && strings.TrimSpace(p.Runner) != ""
}

// ValidateReportMode normalizes and validates a report mode value.
func ValidateReportMode(raw string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(raw))
	switch m {
	case ReportModeBrief, ReportModeDetailed, ReportModeNone:
		return m, nil
	default:
		return "", fmt.Errorf("invalid report mode %q (expected brief, detailed, or none)", raw)
	}
}

// Meta stores structured handoff metadata in YAML frontmatter.
type Meta struct {
	ID         string     `yaml:"id" json:"id"`
	CreatedAt  time.Time  `yaml:"created_at" json:"created_at"`
	Title      string     `yaml:"title,omitempty" json:"title,omitempty"`
	TargetDir  string     `yaml:"target_dir,omitempty" json:"target_dir,omitempty"`
	SourceDir  string     `yaml:"source_dir,omitempty" json:"source_dir,omitempty"`
	Parent     *ParentRef `yaml:"parent,omitempty" json:"parent,omitempty"`
	ReportMode string     `yaml:"report_mode,omitempty" json:"report_mode,omitempty"`
}

// Document represents a saved handoff file.
type Document struct {
	Meta
	File string `json:"file"`
	Body string `json:"body,omitempty"`
}

// SaveInput holds parameters for saving a new handoff document.
type SaveInput struct {
	Title      string
	TargetDir  string
	SourceDir  string
	Parent     *ParentRef
	ReportMode string
	Body       string
	Now        time.Time
}

// Save writes a handoff Markdown document into storeDir with YAML frontmatter.
func Save(storeDir string, in SaveInput) (Document, error) {
	if strings.TrimSpace(storeDir) == "" {
		return Document{}, errors.New("store_dir is empty")
	}
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		return Document{}, fmt.Errorf("create store dir %s: %w", storeDir, err)
	}

	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}

	slug := slugify(in.Title)
	if slug == "" && in.TargetDir != "" {
		slug = slugify(filepath.Base(in.TargetDir))
	}
	if slug == "" {
		slug = "handoff"
	}

	baseID := fmt.Sprintf("%s-%s", now.Format("20060102-150405"), slug)
	id := baseID
	filePath := filepath.Join(storeDir, id+".md")
	for i := 2; i < 1000; i++ {
		if _, err := os.Stat(filePath); errors.Is(err, os.ErrNotExist) {
			break
		}
		id = fmt.Sprintf("%s-%d", baseID, i)
		filePath = filepath.Join(storeDir, id+".md")
	}

	reportMode := ""
	if strings.TrimSpace(in.ReportMode) != "" {
		var err error
		reportMode, err = ValidateReportMode(in.ReportMode)
		if err != nil {
			return Document{}, err
		}
	}

	var parent *ParentRef
	if in.Parent.Valid() {
		parent = &ParentRef{
			Runner: strings.TrimSpace(in.Parent.Runner),
			Target: in.Parent.Target,
		}
	}

	meta := Meta{
		ID:         id,
		CreatedAt:  now.Truncate(time.Second),
		Title:      strings.TrimSpace(in.Title),
		TargetDir:  strings.TrimSpace(in.TargetDir),
		SourceDir:  strings.TrimSpace(in.SourceDir),
		Parent:     parent,
		ReportMode: reportMode,
	}

	fmBytes, err := yaml.Marshal(meta)
	if err != nil {
		return Document{}, fmt.Errorf("marshal frontmatter: %w", err)
	}

	body := strings.TrimLeft(in.Body, "\r\n")
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fmBytes)
	buf.WriteString("---\n\n")
	buf.WriteString(body)
	if !strings.HasSuffix(body, "\n") {
		buf.WriteByte('\n')
	}

	if err := os.WriteFile(filePath, buf.Bytes(), 0o600); err != nil {
		return Document{}, fmt.Errorf("write handoff file %s: %w", filePath, err)
	}

	return Document{
		Meta: meta,
		File: filePath,
		Body: body,
	}, nil
}

// Load reads a handoff document by file path or stored ID.
// Plain Markdown files without frontmatter are also accepted.
func Load(storeDir, idOrPath string) (Document, error) {
	idOrPath = strings.TrimSpace(idOrPath)
	if idOrPath == "" {
		return Document{}, errors.New("handoff file or ID is required")
	}

	candidates := []string{idOrPath}
	if storeDir != "" && !filepath.IsAbs(idOrPath) && !strings.ContainsRune(idOrPath, os.PathSeparator) {
		name := idOrPath
		if !strings.HasSuffix(name, ".md") {
			name += ".md"
		}
		candidates = append(candidates, filepath.Join(storeDir, name))
	}

	var resolvedPath string
	var data []byte
	var lastErr error
	for _, c := range candidates {
		b, err := os.ReadFile(c)
		if err == nil {
			abs, absErr := filepath.Abs(c)
			if absErr == nil {
				resolvedPath = abs
			} else {
				resolvedPath = c
			}
			data = b
			lastErr = nil
			break
		}
		lastErr = err
	}
	if lastErr != nil {
		return Document{}, fmt.Errorf("read handoff %q: %w", idOrPath, lastErr)
	}

	meta, body := splitFrontmatter(string(data))
	if meta.ID == "" {
		meta.ID = strings.TrimSuffix(filepath.Base(resolvedPath), ".md")
	}
	if meta.CreatedAt.IsZero() {
		if st, err := os.Stat(resolvedPath); err == nil {
			meta.CreatedAt = st.ModTime()
		}
	}

	return Document{
		Meta: meta,
		File: resolvedPath,
		Body: body,
	}, nil
}

// List returns saved handoff documents in storeDir sorted newest-first.
func List(storeDir string, limit int) ([]Document, error) {
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read store dir %s: %w", storeDir, err)
	}

	var docs []Document
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		doc, err := Load(storeDir, filepath.Join(storeDir, entry.Name()))
		if err != nil {
			continue
		}
		doc.Body = ""
		docs = append(docs, doc)
	}

	sort.Slice(docs, func(i, j int) bool {
		if !docs[i].CreatedAt.Equal(docs[j].CreatedAt) {
			return docs[i].CreatedAt.After(docs[j].CreatedAt)
		}
		return docs[i].ID > docs[j].ID
	})

	if limit > 0 && len(docs) > limit {
		docs = docs[:limit]
	}
	return docs, nil
}

// Clean deletes stored handoff Markdown files, launch sidecars, and reports older than olderThan.
func Clean(storeDir string, olderThan time.Duration, dryRun bool, now time.Time) ([]string, error) {
	if now.IsZero() {
		now = time.Now()
	}
	cutoff := now.Add(-olderThan)
	var removed []string

	if entries, err := os.ReadDir(storeDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			fullPath := filepath.Join(storeDir, entry.Name())
			doc, err := Load(storeDir, fullPath)
			if err != nil {
				continue
			}
			if olderThan == 0 || doc.CreatedAt.Before(cutoff) {
				if !dryRun {
					if err := os.Remove(fullPath); err != nil {
						return nil, fmt.Errorf("remove %s: %w", fullPath, err)
					}
				}
				removed = append(removed, fullPath)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read store dir %s: %w", storeDir, err)
	}

	reportRemoved, err := cleanReports(storeDir, olderThan, cutoff, dryRun)
	if err != nil {
		return nil, err
	}
	removed = append(removed, reportRemoved...)

	launchRemoved, err := cleanLaunches(storeDir, olderThan, cutoff, dryRun)
	if err != nil {
		return nil, err
	}
	removed = append(removed, launchRemoved...)

	sort.Strings(removed)
	return removed, nil
}

// ParseDuration extends time.ParseDuration with day ('d') and week ('w') units.
func ParseDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, errors.New("duration is empty")
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(s, "d"), 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	if strings.HasSuffix(s, "w") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(s, "w"), 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		return time.Duration(n * float64(7*24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	return d, nil
}

func splitFrontmatter(content string) (Meta, string) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return Meta{}, content
	}
	rest := normalized[len("---\n"):]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			idx = len(rest) - len("\n---")
		} else {
			return Meta{}, content
		}
	}
	fmRaw := rest[:idx]
	var meta Meta
	if err := yaml.Unmarshal([]byte(fmRaw), &meta); err != nil {
		return Meta{}, content
	}
	after := rest[idx+len("\n---"):]
	after = strings.TrimLeft(after, "\n")
	return meta, after
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}
