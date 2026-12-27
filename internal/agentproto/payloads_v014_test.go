package agentproto

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestRunDispatchPayloadV014RoundTripAndValidation(t *testing.T) {
	t.Parallel()
	in := RunDispatchPayload{
		RunID:             "run-v014",
		BackupID:          "bak-1",
		BackupName:        "photos",
		Operation:         "backup",
		RepoURL:           "rest:https://rest.example.com/repo",
		ResticPassword:    "secret-pass",
		Sources:           []string{"/photos"},
		Excludes:          []string{"*.tmp"},
		IExcludes:         []string{"*.jpg"},
		ExcludeFiles:      []string{"/etc/restic.exclude"},
		ExcludeCaches:     true,
		ExcludeIfPresent:  []string{".nobackup"},
		ExcludeLargerThan: "500M",
		OneFileSystem:     true,
		Host:              "explicit-host",
		Compression:       "off",
		SkipIfUnchanged:   true,
		LimitUpload:       1024,
		LimitDownload:     2048,
		ReadConcurrency:   8,
		Tags:              []string{"media"},
	}
	frame, err := NewFrame(FrameRunDispatch, in)
	if err != nil {
		t.Fatalf("NewFrame() error = %v", err)
	}
	got, err := DecodePayload[RunDispatchPayload](frame)
	if err != nil {
		t.Fatalf("DecodePayload() error = %v", err)
	}
	if !slices.Equal(got.IExcludes, in.IExcludes) ||
		!slices.Equal(got.ExcludeFiles, in.ExcludeFiles) ||
		!got.ExcludeCaches ||
		!slices.Equal(got.ExcludeIfPresent, in.ExcludeIfPresent) ||
		got.ExcludeLargerThan != in.ExcludeLargerThan ||
		!got.OneFileSystem ||
		got.Host != in.Host ||
		got.Compression != in.Compression ||
		!got.SkipIfUnchanged ||
		got.LimitUpload != in.LimitUpload ||
		got.LimitDownload != in.LimitDownload ||
		got.ReadConcurrency != in.ReadConcurrency {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", got, in)
	}

	// Backward compatibility: older JSON omitting all v0.1.4 fields validates cleanly.
	legacyJSON := `{"run_id":"r1","operation":"backup","repo_url":"/repo","restic_password":"pw","sources":["/data"]}`
	var legacy RunDispatchPayload
	if err := json.Unmarshal([]byte(legacyJSON), &legacy); err != nil {
		t.Fatalf("unmarshal legacy payload error = %v", err)
	}
	if err := legacy.Validate(); err != nil {
		t.Fatalf("legacy.Validate() error = %v", err)
	}

	// Invalid field rejections (without echoing arbitrary raw input).
	secretSentinel := "secret-invalid-value-999"
	cases := []struct {
		name   string
		mutate func(*RunDispatchPayload)
	}{
		{"invalid compression", func(p *RunDispatchPayload) { p.Compression = secretSentinel }},
		{"invalid exclude_larger_than", func(p *RunDispatchPayload) { p.ExcludeLargerThan = secretSentinel }},
		{"IEC MiB exclude_larger_than", func(p *RunDispatchPayload) { p.ExcludeLargerThan = "500MiB" }},
		{"IEC GiB exclude_larger_than", func(p *RunDispatchPayload) { p.ExcludeLargerThan = "2GiB" }},
		{"multi-char KB exclude_larger_than", func(p *RunDispatchPayload) { p.ExcludeLargerThan = "1KB" }},
		{"hex exclude_larger_than", func(p *RunDispatchPayload) { p.ExcludeLargerThan = "0x10" }},
		{"decimal exclude_larger_than", func(p *RunDispatchPayload) { p.ExcludeLargerThan = "1.5G" }},
		{"negative limit_upload", func(p *RunDispatchPayload) { p.LimitUpload = -1 }},
		{"negative limit_download", func(p *RunDispatchPayload) { p.LimitDownload = -1 }},
		{"negative read_concurrency", func(p *RunDispatchPayload) { p.ReadConcurrency = -1 }},
		{"too high read_concurrency", func(p *RunDispatchPayload) { p.ReadConcurrency = 33 }},
		{"control char host", func(p *RunDispatchPayload) { p.Host = "bad\nhost" }},
		{"blank iexclude", func(p *RunDispatchPayload) { p.IExcludes = []string{"  "} }},
		{"blank exclude_file", func(p *RunDispatchPayload) { p.ExcludeFiles = []string{""} }},
		{"blank exclude_if_present", func(p *RunDispatchPayload) { p.ExcludeIfPresent = []string{" "} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := in
			tc.mutate(&p)
			err := p.Validate()
			if err == nil {
				t.Fatalf("Validate(%s) = nil, want error", tc.name)
			}
			if strings.Contains(err.Error(), secretSentinel) {
				t.Fatalf("Validate(%s) echoed raw value: %v", tc.name, err)
			}
		})
	}
}
