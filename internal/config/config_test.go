package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ablack/truenas-zfs-unlocker/internal/config"
)

func TestLoadBasicEnv(t *testing.T) {
	env := []string{
		"TRUENAS_HOST=10.0.0.5:443",
		"TRUENAS_API_KEY=1-secretapikey",
		"TRUENAS_USERNAME=backup-svc",
		"SKIP_CERT_VERIFY=true",
		"CRONTAB=*/10 * * * * unlock",
		"TZ=America/Chicago",
		"ZFS__tank__photos=photo-pass",
		"ZFS__tank__backups__offsite=nested-pass",
	}

	cfg, err := config.Load(env, true)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.Host != "10.0.0.5:443" {
		t.Errorf("Host = %q, want %q", cfg.Host, "10.0.0.5:443")
	}
	if cfg.APIKey != "1-secretapikey" {
		t.Errorf("APIKey = %q, want %q", cfg.APIKey, "1-secretapikey")
	}
	if cfg.Username != "backup-svc" {
		t.Errorf("Username = %q, want %q", cfg.Username, "backup-svc")
	}
	if !cfg.SkipCertVerify {
		t.Errorf("SkipCertVerify = false, want true")
	}
	if cfg.Crontab != "*/10 * * * * unlock" {
		t.Errorf("Crontab = %q, want %q", cfg.Crontab, "*/10 * * * * unlock")
	}
	if cfg.Timezone != "America/Chicago" {
		t.Errorf("Timezone = %q, want %q", cfg.Timezone, "America/Chicago")
	}
	if len(cfg.Datasets) != 2 {
		t.Fatalf("len(Datasets) = %d, want 2", len(cfg.Datasets))
	}
	// Datasets should be sorted deterministically by path
	if cfg.Datasets[0].Path != "tank/backups/offsite" || cfg.Datasets[0].Passphrase != "nested-pass" {
		t.Errorf("Datasets[0] = %+v, want tank/backups/offsite", cfg.Datasets[0])
	}
	if cfg.Datasets[1].Path != "tank/photos" || cfg.Datasets[1].Passphrase != "photo-pass" {
		t.Errorf("Datasets[1] = %+v, want tank/photos", cfg.Datasets[1])
	}
}

func TestLoadFileSecretsOverrideAndTrimNewline(t *testing.T) {
	dir := t.TempDir()
	apiKeyFile := filepath.Join(dir, "api_key")
	passFile := filepath.Join(dir, "dataset_key")

	if err := os.WriteFile(apiKeyFile, []byte("2-from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(passFile, []byte("secret=with=equals\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := []string{
		"TRUENAS_HOST=nas.example.com",
		"TRUENAS_API_KEY=ignored-inline",
		"FILE__TRUENAS_API_KEY=" + apiKeyFile,
		"FILE__ZFS__pool__vault=" + passFile,
	}

	cfg, err := config.Load(env, false)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.APIKey != "2-from-file" {
		t.Errorf("APIKey = %q, want %q", cfg.APIKey, "2-from-file")
	}
	if len(cfg.Datasets) != 1 {
		t.Fatalf("len(Datasets) = %d, want 1", len(cfg.Datasets))
	}
	if cfg.Datasets[0].Path != "pool/vault" || cfg.Datasets[0].Passphrase != "secret=with=equals" {
		t.Errorf("Datasets[0] = %+v, want pool/vault with trimmed secret", cfg.Datasets[0])
	}
}

func TestLoadMissingSecretFileFails(t *testing.T) {
	env := []string{
		"TRUENAS_HOST=nas.example.com",
		"FILE__TRUENAS_API_KEY=/nonexistent/secret/file",
		"ZFS__pool__data=pass",
	}

	_, err := config.Load(env, false)
	if err == nil {
		t.Fatal("expected error for missing FILE__ secret, got nil")
	}
}

func TestLoadValidationErrors(t *testing.T) {
	cases := []struct {
		name           string
		env            []string
		requireCrontab bool
		wantErrSubstr  string
	}{
		{
			name:          "missing host",
			env:           []string{"TRUENAS_API_KEY=key", "ZFS__pool__data=pass"},
			wantErrSubstr: "TRUENAS_HOST",
		},
		{
			name:          "missing api key",
			env:           []string{"TRUENAS_HOST=nas.local", "ZFS__pool__data=pass"},
			wantErrSubstr: "TRUENAS_API_KEY",
		},
		{
			name:          "missing datasets",
			env:           []string{"TRUENAS_HOST=nas.local", "TRUENAS_API_KEY=key"},
			wantErrSubstr: "ZFS__",
		},
		{
			name:           "missing crontab in daemon mode",
			env:            []string{"TRUENAS_HOST=nas.local", "TRUENAS_API_KEY=key", "ZFS__pool__data=pass"},
			requireCrontab: true,
			wantErrSubstr:  "CRONTAB",
		},
		{
			name:          "invalid skip cert verify",
			env:           []string{"TRUENAS_HOST=nas.local", "TRUENAS_API_KEY=key", "ZFS__pool__data=pass", "SKIP_CERT_VERIFY=maybe"},
			wantErrSubstr: "SKIP_CERT_VERIFY",
		},
		{
			name:          "invalid dataset env var without dataset name",
			env:           []string{"TRUENAS_HOST=nas.local", "TRUENAS_API_KEY=key", "ZFS__onlypool=pass"},
			wantErrSubstr: "ZFS__onlypool",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Load(tc.env, tc.requireCrontab)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErrSubstr)
			}
			if !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErrSubstr)
			}
		})
	}
}

func TestConfigStringRedactsSecrets(t *testing.T) {
	env := []string{
		"TRUENAS_HOST=nas.local",
		"TRUENAS_API_KEY=super-secret-api-key",
		"ZFS__tank__vault=super-secret-passphrase",
	}

	cfg, err := config.Load(env, false)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	s := cfg.String()
	if strings.Contains(s, "super-secret-api-key") {
		t.Errorf("String() leaked APIKey: %s", s)
	}
	if strings.Contains(s, "super-secret-passphrase") {
		t.Errorf("String() leaked Passphrase: %s", s)
	}
	if !strings.Contains(s, "tank/vault") {
		t.Errorf("String() should include dataset path: %s", s)
	}
}
