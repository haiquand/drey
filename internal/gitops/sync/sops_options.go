package sync

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/haiquand/drey/internal/gitops/sops"
)

// sopsOptionsForPlan resolves SOPS environment options at plan time. Process
// env (SOPS_AGE_KEY_FILE / SOPS_AGE_KEY) or explicit test Options.Env take
// precedence; otherwise the sealed UI-stored age key is decrypted in memory and
// passed via Options.Env as SOPS_AGE_KEY for in-process decryption. The key
// never touches disk or logs and is registered with the redactor.
func (e *Engine) sopsOptionsForPlan(ctx context.Context, red *redactor) (sops.Options, bool, error) {
	opts := e.sopsOptions
	if opts.Logger == nil {
		opts.Logger = e.logger
	}
	opts.Env = append([]string(nil), opts.Env...)
	hasKey := envEntryPresent(opts.Env, "SOPS_AGE_KEY") || envEntryPresent(opts.Env, "SOPS_AGE_KEY_FILE") ||
		strings.TrimSpace(os.Getenv("SOPS_AGE_KEY")) != "" || strings.TrimSpace(os.Getenv("SOPS_AGE_KEY_FILE")) != ""
	if hasKey {
		return opts, true, nil
	}
	stored, err := e.store.DecryptSopsAgeKey(ctx)
	if err != nil {
		return opts, false, fmt.Errorf("gitops sync: load SOPS age key: %w", err)
	}
	key := strings.TrimSpace(string(stored))
	if key == "" {
		return opts, false, nil
	}
	if red != nil {
		red.add(key)
	}
	opts.Env = append(opts.Env, "SOPS_AGE_KEY="+key)
	return opts, true, nil
}

func envEntryPresent(entries []string, key string) bool {
	prefix := key + "="
	for _, entry := range entries {
		if strings.HasPrefix(entry, prefix) && strings.TrimSpace(strings.TrimPrefix(entry, prefix)) != "" {
			return true
		}
	}
	return false
}
