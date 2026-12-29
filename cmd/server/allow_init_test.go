package main

import "testing"

func TestIssue96LoadConfigAllowInitNonemptyDir(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(default) error = %v", err)
	}
	if cfg.allowInitNonemptyDir {
		t.Fatal("allowInitNonemptyDir default = true, want false")
	}

	for _, raw := range []string{"true", "1", "TRUE"} {
		cfg, err = loadConfigArgs(nil, envMap(map[string]string{"DREY_ALLOW_INIT_NONEMPTY_DIR": raw}))
		if err != nil {
			t.Fatalf("loadConfigArgs(env %q) error = %v", raw, err)
		}
		if !cfg.allowInitNonemptyDir {
			t.Fatalf("loadConfigArgs(env %q) allowInitNonemptyDir = false, want true", raw)
		}
	}

	cfg, err = loadConfigArgs([]string{"--allow-init-nonempty-dir"}, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(--allow-init-nonempty-dir) error = %v", err)
	}
	if !cfg.allowInitNonemptyDir {
		t.Fatal("--allow-init-nonempty-dir did not enable the flag")
	}

	cfg, err = loadConfigArgs([]string{"--allow-init-nonempty-dir=false"}, envMap(map[string]string{"DREY_ALLOW_INIT_NONEMPTY_DIR": "true"}))
	if err != nil {
		t.Fatalf("loadConfigArgs(false override) error = %v", err)
	}
	if cfg.allowInitNonemptyDir {
		t.Fatal("explicit flag false did not override env true")
	}

	if _, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_ALLOW_INIT_NONEMPTY_DIR": "not-a-bool"})); err == nil {
		t.Fatal("loadConfigArgs accepted invalid DREY_ALLOW_INIT_NONEMPTY_DIR")
	}
}
