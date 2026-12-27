package core

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateBackupOptions(t *testing.T) {
	t.Parallel()
	validCases := []BackupOptions{
		{},
		{Compression: "auto", ReadConcurrency: 0},
		{Compression: "off", LimitUpload: 0, LimitDownload: 0, ReadConcurrency: 1},
		{Compression: "max", LimitUpload: 1024, LimitDownload: 2048, ReadConcurrency: 32, ExcludeLargerThan: "100M"},
		{ExcludeLargerThan: "1G"},
		{ExcludeLargerThan: "1T"},
		{ExcludeLargerThan: "512B"},
		{ExcludeLargerThan: "1024"},
		{ExcludeLargerThan: "1024b"},
		{ExcludeLargerThan: "10m"},
		{ExcludeLargerThan: "50k"},
		{Host: "nas-01.local"},
	}
	for _, opts := range validCases {
		if err := ValidateBackupOptions(opts); err != nil {
			t.Fatalf("ValidateBackupOptions(%+v) unexpected error = %v", opts, err)
		}
	}

	secret := "bad-secret-value-not-echoed"
	invalidCases := []struct {
		name string
		opts BackupOptions
	}{
		{"invalid compression", BackupOptions{Compression: secret}},
		{"negative limit_upload", BackupOptions{LimitUpload: -1}},
		{"negative limit_download", BackupOptions{LimitDownload: -1}},
		{"negative read_concurrency", BackupOptions{ReadConcurrency: -1}},
		{"read_concurrency > 32", BackupOptions{ReadConcurrency: 33}},
		{"invalid size text", BackupOptions{ExcludeLargerThan: secret}},
		{"negative size", BackupOptions{ExcludeLargerThan: "-100M"}},
		{"unknown unit", BackupOptions{ExcludeLargerThan: "100X"}},
		{"IEC KiB rejected by restic", BackupOptions{ExcludeLargerThan: "256KiB"}},
		{"IEC MiB rejected by restic", BackupOptions{ExcludeLargerThan: "10MiB"}},
		{"IEC GiB rejected by restic", BackupOptions{ExcludeLargerThan: "2GiB"}},
		{"IEC TiB rejected by restic", BackupOptions{ExcludeLargerThan: "1TiB"}},
		{"multi-char KB rejected by restic", BackupOptions{ExcludeLargerThan: "1KB"}},
		{"hex size rejected by restic", BackupOptions{ExcludeLargerThan: "0x10"}},
		{"decimal size rejected by restic", BackupOptions{ExcludeLargerThan: "1.5G"}},
		{"size with spaces", BackupOptions{ExcludeLargerThan: "100 M"}},
		{"size with shell metachar", BackupOptions{ExcludeLargerThan: "100M;id"}},
		{"control char in host", BackupOptions{Host: "bad\nhost"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateBackupOptions(tc.opts)
			if err == nil {
				t.Fatalf("ValidateBackupOptions(%s) = nil, want error", tc.name)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("ValidateBackupOptions(%s) leaked raw value: %v", tc.name, err)
			}
		})
	}
}

func TestResolveHostPrecedence(t *testing.T) {
	t.Parallel()
	getenv := func(v string) func(string) string {
		return func(k string) string {
			if k == EnvHostName {
				return v
			}
			return ""
		}
	}
	inContainer := func(path string) bool { return path == "/.dockerenv" }
	inPodman := func(path string) bool { return path == "/run/.containerenv" }
	noContainer := func(string) bool { return false }
	hostOK := func() (string, error) { return "bare-metal-01", nil }
	hostErr := func() (string, error) { return "", errors.New("boom") }

	tests := []struct {
		name      string
		explicit  string
		agentName string
		envHost   string
		exists    func(string) bool
		hostname  func() (string, error)
		want      string
	}{
		{"explicit wins over all", "custom-host", "agent-a", "env-host", inContainer, hostOK, "custom-host"},
		{"agent name wins over env and container", " ", "agent-a", "env-host", inContainer, hostOK, "agent-a"},
		{"DREY_HOST_NAME wins over container", "", "", "env-host", inContainer, hostOK, "env-host"},
		{"docker container defaults to drey-server", "", "", "", inContainer, hostOK, DefaultContainerHostName},
		{"podman container defaults to drey-server", "", "", "", inPodman, hostOK, DefaultContainerHostName},
		{"bare metal falls back to os.Hostname", "", "", "", noContainer, hostOK, "bare-metal-01"},
		{"bare metal hostname error returns empty", "", "", "", noContainer, hostErr, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveHostWith(tc.explicit, tc.agentName, getenv(tc.envHost), tc.exists, tc.hostname); got != tc.want {
				t.Fatalf("resolveHostWith() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSplitRepoLocationCredentials(t *testing.T) {
	t.Parallel()
	clean, u, p := splitRepoLocationCredentials("rest:https://user:s3cr3t@rest.example.com/repo")
	if clean != "rest:https://rest.example.com/repo" || u != "user" || p != "s3cr3t" {
		t.Fatalf("rest:https got (%q, %q, %q), want (%q, %q, %q)",
			clean, u, p, "rest:https://rest.example.com/repo", "user", "s3cr3t")
	}

	clean, u, p = splitRepoLocationCredentials("rest:http://drey:ephem_tok@127.0.0.1:8000/rest/main")
	if clean != "rest:http://127.0.0.1:8000/rest/main" || u != "drey" || p != "ephem_tok" {
		t.Fatalf("rest:http got (%q, %q, %q)", clean, u, p)
	}

	clean, u, p = splitRepoLocationCredentials("https://alice:hunter2@rest.example.com/repo")
	if clean != "https://rest.example.com/repo" || u != "alice" || p != "hunter2" {
		t.Fatalf("got (%q, %q, %q)", clean, u, p)
	}

	clean, u, p = splitRepoLocationCredentials("/srv/local/repo")
	if clean != "/srv/local/repo" || u != "" || p != "" {
		t.Fatalf("local path got (%q, %q, %q)", clean, u, p)
	}

	clean, u, p = splitRepoLocationCredentials("rest:https://rest.example.com/repo")
	if clean != "rest:https://rest.example.com/repo" || u != "" || p != "" {
		t.Fatalf("clean rest: URL got (%q, %q, %q)", clean, u, p)
	}
}
