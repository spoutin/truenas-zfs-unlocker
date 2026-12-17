package config

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Dataset represents a ZFS dataset path and its encryption passphrase.
type Dataset struct {
	Path       string
	Passphrase string
}

// Config holds the runtime configuration for truenas-zfs-unlocker.
type Config struct {
	Host           string
	APIKey         string
	Username       string
	SkipCertVerify bool
	Crontab        string
	Timezone       string
	Datasets       []Dataset
}

// String returns a safe loggable summary with secrets redacted.
func (c Config) String() string {
	paths := make([]string, len(c.Datasets))
	for i, d := range c.Datasets {
		paths[i] = d.Path
	}
	return fmt.Sprintf(
		"host=%q username=%q skip_cert_verify=%t tz=%q datasets=%v",
		c.Host, c.Username, c.SkipCertVerify, c.Timezone, paths,
	)
}

// Load parses environment variables (typically os.Environ()), resolving FILE__*
// Docker secret references and validating required fields.
func Load(environ []string, requireCrontab bool) (Config, error) {
	vars := make(map[string]string, len(environ))
	fileVars := make(map[string]string)

	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(k, "FILE__") {
			fileVars[strings.TrimPrefix(k, "FILE__")] = v
		} else {
			vars[k] = v
		}
	}

	// FILE__* overrides matching inline env vars.
	for k, path := range fileVars {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("reading secret file for FILE__%s (%s): %w", k, path, err)
		}
		vars[k] = strings.TrimRight(string(data), "\r\n")
	}

	cfg := Config{
		Host:     strings.TrimSpace(vars["TRUENAS_HOST"]),
		APIKey:   vars["TRUENAS_API_KEY"],
		Username: strings.TrimSpace(vars["TRUENAS_USERNAME"]),
		Crontab:  strings.TrimSpace(vars["CRONTAB"]),
		Timezone: strings.TrimSpace(vars["TZ"]),
	}

	if cfg.Timezone == "" {
		cfg.Timezone = "UTC"
	}

	if raw := strings.TrimSpace(vars["SKIP_CERT_VERIFY"]); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid SKIP_CERT_VERIFY value %q: %w", raw, err)
		}
		cfg.SkipCertVerify = parsed
	}

	if cfg.Host == "" {
		return Config{}, fmt.Errorf("missing required environment variable TRUENAS_HOST")
	}
	if cfg.APIKey == "" {
		return Config{}, fmt.Errorf("missing required environment variable TRUENAS_API_KEY")
	}
	if requireCrontab && cfg.Crontab == "" {
		return Config{}, fmt.Errorf("missing required environment variable CRONTAB")
	}

	for k, v := range vars {
		if !strings.HasPrefix(k, "ZFS__") {
			continue
		}
		rest := strings.TrimPrefix(k, "ZFS__")
		parts := strings.Split(rest, "__")
		if len(parts) < 2 {
			return Config{}, fmt.Errorf("invalid dataset variable %q: expected ZFS__<pool>__<dataset>", k)
		}
		for _, p := range parts {
			if p == "" {
				return Config{}, fmt.Errorf("invalid dataset variable %q: empty path segment", k)
			}
		}
		if v == "" {
			return Config{}, fmt.Errorf("empty passphrase for dataset variable %q", k)
		}
		cfg.Datasets = append(cfg.Datasets, Dataset{
			Path:       strings.Join(parts, "/"),
			Passphrase: v,
		})
	}

	if len(cfg.Datasets) == 0 {
		return Config{}, fmt.Errorf("missing ZFS__<pool>__<dataset> environment variables")
	}

	sort.Slice(cfg.Datasets, func(i, j int) bool {
		return cfg.Datasets[i].Path < cfg.Datasets[j].Path
	})

	return cfg, nil
}
