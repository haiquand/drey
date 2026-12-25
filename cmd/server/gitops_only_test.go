package main

import "testing"

func TestLoadConfigGitOpsOnly(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfig(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfig(default) error = %v", err)
	}
	if cfg.gitopsOnly {
		t.Fatal("gitopsOnly default = true, want false")
	}

	for _, raw := range []string{"true", "1", "TRUE"} {
		cfg, err = loadConfig(nil, envMap(map[string]string{"DREY_GITOPS_ONLY": raw}))
		if err != nil {
			t.Fatalf("loadConfig(env %q) error = %v", raw, err)
		}
		if !cfg.gitopsOnly {
			t.Fatalf("loadConfig(env %q) gitopsOnly = false, want true", raw)
		}
	}

	for _, raw := range []string{"false", "0", "FALSE"} {
		cfg, err = loadConfig(nil, envMap(map[string]string{"DREY_GITOPS_ONLY": raw}))
		if err != nil {
			t.Fatalf("loadConfig(env %q) error = %v", raw, err)
		}
		if cfg.gitopsOnly {
			t.Fatalf("loadConfig(env %q) gitopsOnly = true, want false", raw)
		}
	}

	if _, err := loadConfig(nil, envMap(map[string]string{"DREY_GITOPS_ONLY": "not-a-bool"})); err == nil {
		t.Fatal("loadConfig accepted invalid DREY_GITOPS_ONLY")
	}
}
