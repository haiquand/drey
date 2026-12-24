package main

import "testing"

func TestLoadConfigPublicURL(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfig(nil, envMap(map[string]string{"DREY_PUBLIC_URL": "https://drey.example.com/"}))
	if err != nil {
		t.Fatalf("loadConfig(env public url) error = %v", err)
	}
	if cfg.publicURL != "https://drey.example.com" {
		t.Fatalf("publicURL = %q, want trimmed base URL", cfg.publicURL)
	}

	cfg, err = loadConfig([]string{"--public-url", "https://cli.example.com/prefix/"}, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfig(flag public url) error = %v", err)
	}
	if cfg.publicURL != "https://cli.example.com/prefix" {
		t.Fatalf("publicURL = %q, want CLI override", cfg.publicURL)
	}

	if _, err := loadConfig(nil, envMap(map[string]string{"DREY_PUBLIC_URL": "ftp://example.com"})); err == nil {
		t.Fatal("loadConfig accepted non-http public URL")
	}
}
