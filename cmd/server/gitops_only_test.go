package main

import "testing"

func TestLoadConfigGitOpsOnly(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(default) error = %v", err)
	}
	if cfg.gitopsOnly {
		t.Fatal("gitopsOnly default = true, want false")
	}

	for _, raw := range []string{"true", "1", "TRUE"} {
		cfg, err = loadConfigArgs(nil, envMap(map[string]string{"DREY_GITOPS_ONLY": raw}))
		if err != nil {
			t.Fatalf("loadConfigArgs(env %q) error = %v", raw, err)
		}
		if !cfg.gitopsOnly {
			t.Fatalf("loadConfigArgs(env %q) gitopsOnly = false, want true", raw)
		}
	}

	for _, raw := range []string{"false", "0", "FALSE"} {
		cfg, err = loadConfigArgs(nil, envMap(map[string]string{"DREY_GITOPS_ONLY": raw}))
		if err != nil {
			t.Fatalf("loadConfigArgs(env %q) error = %v", raw, err)
		}
		if cfg.gitopsOnly {
			t.Fatalf("loadConfigArgs(env %q) gitopsOnly = true, want false", raw)
		}
	}

	if _, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_GITOPS_ONLY": "not-a-bool"})); err == nil {
		t.Fatal("loadConfigArgs accepted invalid DREY_GITOPS_ONLY")
	}
}
