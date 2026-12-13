package plugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ramory-l/hof/internal/config"
)

var validPluginName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// InstallOptions controls `hof runner install <source>`.
type InstallOptions struct {
	Source string // short name ("rex"), local file path, or http(s) URL
	Name   string // optional explicit runner name override
	Ref    string // git branch or tag for official registry repo (default: main)
}

// InstallResult describes an installed runner plugin.
type InstallResult struct {
	Name   string         `json:"name"`
	Path   string         `json:"path"`
	From   string         `json:"from"`
	Status StatusResponse `json:"status"`
}

// Install downloads or copies a runner plugin into cfg.PluginsDir, marks it
// executable, and validates that it speaks the `status` protocol.
func Install(ctx context.Context, cfg config.Resolved, opts InstallOptions) (InstallResult, error) {
	src := strings.TrimSpace(opts.Source)
	if src == "" {
		return InstallResult{}, errors.New("runner name, file path, or URL is required")
	}

	var (
		data []byte
		from string
		name = strings.TrimSpace(opts.Name)
		err  error
	)

	switch {
	case strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://"):
		from = src
		if name == "" {
			name = inferNameFromPath(src)
		}
		data, err = fetchURL(ctx, src)
	case isLocalSource(src):
		home, _ := os.UserHomeDir()
		expanded := config.ExpandPath(src, home, os.Getenv)
		abs, absErr := filepath.Abs(expanded)
		if absErr != nil {
			return InstallResult{}, absErr
		}
		from = abs
		if name == "" {
			name = inferNameFromPath(abs)
		}
		data, err = os.ReadFile(abs)
	default:
		if name == "" {
			name = src
		}
		if err := validateName(name); err != nil {
			return InstallResult{}, err
		}
		ref := strings.TrimSpace(opts.Ref)
		if ref == "" {
			ref = "main"
		}
		repo := strings.TrimSpace(cfg.RegistryRepo)
		if repo == "" {
			repo = config.DefaultRegistryRepo
		}
		rawURL := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/runners/%s/%s%s", repo, ref, name, PluginPrefix, name)
		from = rawURL
		data, err = fetchURL(ctx, rawURL)
	}
	if err != nil {
		return InstallResult{}, fmt.Errorf("fetch runner %q: %w", src, err)
	}

	if err := validateName(name); err != nil {
		return InstallResult{}, err
	}
	if len(data) == 0 {
		return InstallResult{}, fmt.Errorf("downloaded plugin %q is empty", name)
	}

	if err := os.MkdirAll(cfg.PluginsDir, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("create plugins dir %s: %w", cfg.PluginsDir, err)
	}

	dst := filepath.Join(cfg.PluginsDir, PluginPrefix+name)
	tmpFile, err := os.CreateTemp(cfg.PluginsDir, ".hof-install-*")
	if err != nil {
		return InstallResult{}, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return InstallResult{}, fmt.Errorf("write plugin: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return InstallResult{}, err
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("chmod plugin: %w", err)
	}

	// Sanity-check that the executable implements `status` JSON before activating it.
	wd, _ := os.Getwd()
	statusResp, err := callStatus(ctx, tmpPath, StatusRequest{Dir: wd})
	if err != nil {
		return InstallResult{}, fmt.Errorf("plugin %q failed protocol check (`status`): %w", name, err)
	}

	if err := os.Rename(tmpPath, dst); err != nil {
		return InstallResult{}, fmt.Errorf("activate plugin %s: %w", dst, err)
	}
	cleanupTmp = false

	return InstallResult{
		Name:   name,
		Path:   dst,
		From:   from,
		Status: statusResp,
	}, nil
}

// Remove deletes an installed plugin from cfg.PluginsDir.
func Remove(cfg config.Resolved, name string) (string, error) {
	name = strings.TrimSpace(name)
	if err := validateName(name); err != nil {
		return "", err
	}
	dst := filepath.Join(cfg.PluginsDir, PluginPrefix+name)
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("runner plugin %q is not installed in %s", name, cfg.PluginsDir)
	}
	if err := os.Remove(dst); err != nil {
		return "", fmt.Errorf("remove plugin %s: %w", dst, err)
	}
	return dst, nil
}

func validateName(name string) error {
	if name == "" {
		return errors.New("runner name is empty")
	}
	if name == "manual" || name == config.DefaultRunnerAuto {
		return fmt.Errorf("runner name %q is reserved", name)
	}
	if !validPluginName.MatchString(name) {
		return fmt.Errorf("invalid runner name %q (use lowercase letters, digits, '-' or '_')", name)
	}
	return nil
}

func inferNameFromPath(p string) string {
	base := filepath.Base(strings.Split(p, "?")[0])
	base = strings.TrimPrefix(base, PluginPrefix)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	return strings.ToLower(strings.TrimSpace(base))
}

func isLocalSource(src string) bool {
	if strings.HasPrefix(src, "/") || strings.HasPrefix(src, "./") || strings.HasPrefix(src, "../") || strings.HasPrefix(src, "~/") {
		return true
	}
	if strings.ContainsRune(src, os.PathSeparator) {
		return true
	}
	_, err := os.Stat(src)
	return err == nil
}

func fetchURL(ctx context.Context, rawURL string) ([]byte, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	const maxPluginBytes = 32 << 20
	return io.ReadAll(io.LimitReader(resp.Body, maxPluginBytes))
}
