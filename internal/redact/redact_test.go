package redact

import (
	"errors"
	"strings"
	"testing"
)

func TestSecretsOverlappingAndEdgeCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		secrets []string
		want    string
	}{
		{
			name:    "overlapping substrings longest first",
			input:   "a=abcdef b=abcd c=ab d=bc",
			secrets: []string{"ab", "bc", "abcd", "abcdef"},
			want:    "a=*** b=*** c=*** d=***",
		},
		{
			name:    "duplicate and empty values",
			input:   "pw=secret123 ok",
			secrets: []string{"", "secret", "secret123", "secret123", ""},
			want:    "pw=*** ok",
		},
		{
			name:    "utf8 multibyte secret",
			input:   "错误：密钥=秘密值-12345 结束",
			secrets: []string{"秘密值", "秘密值-12345"},
			want:    "错误：密钥=*** 结束",
		},
		{
			name:    "exact secret wrapping token prefix redacted as whole",
			input:   "err=prefix_drey_pat_sample_suffix ok",
			secrets: []string{"prefix_drey_pat_sample_suffix"},
			want:    "err=*** ok",
		},
		{
			name:    "empty input",
			input:   "",
			secrets: []string{"abc"},
			want:    "",
		},
		{
			name:    "normal prose untouched",
			input:   "backup completed for /data/documents with 42 files",
			secrets: []string{"unrelated"},
			want:    "backup completed for /data/documents with 42 files",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Secrets(tc.input, tc.secrets...); got != tc.want {
				t.Fatalf("Secrets() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPatternsCoversAllCredentialShapes(t *testing.T) {
	t.Parallel()
	// Synthetic dummy values only (never real credentials).
	cases := []struct {
		name  string
		input string
		leak  string
		want  string
	}{
		{"url userinfo", "clone https://alice:s3cr3t@example.com/repo.git", "s3cr3t", "https://***@example.com/repo.git"},
		{"drey_ag_", "tok drey_ag_synthetic_test_01", "synthetic_test_01", "tok ***"},
		{"drey_ep_", "tok drey_ep_synthetic_test_02", "synthetic_test_02", "tok ***"},
		{"drey_rp_", "tok drey_rp_synthetic_test_03", "synthetic_test_03", "tok ***"},
		{"drey_pat_", "tok drey_pat_synthetic_test_04", "synthetic_test_04", "tok ***"},
		{"drey_sess_", "tok drey_sess_synthetic_test_05", "synthetic_test_05", "tok ***"},
		{"drey_join_", "tok drey_join_synthetic_test_06", "synthetic_test_06", "tok ***"},
		{"age secret key", "AGE-SECRET-KEY-1SYNTHETICTESTKEYEXAMPLE", "1SYNTHETICTESTKEYEXAMPLE", "***"},
		{"authorization multi-segment", "Authorization: Bearer part-one part-two", "part-two", "Authorization: ***"},
		{"git config value with spaces", "GIT_CONFIG_VALUE_0=Authorization: Bearer abc def", "abc def", "GIT_CONFIG_VALUE_0=***"},
		{"sensitive env assignment", "RESTIC_PASSWORD=my-secret-value ok", "my-secret-value", "RESTIC_PASSWORD=*** ok"},
		{"sops ref", "read sops://secrets/prod.yaml#db.pass done", "prod.yaml", "read *** done"},
		{"github classic style", "ghp_" + strings.Repeat("a", 20), strings.Repeat("a", 20), "***"},
		{"github fine-grained style", "github_pat_" + strings.Repeat("b", 20), strings.Repeat("b", 20), "***"},
		{"gitlab style", "glpat-" + strings.Repeat("c", 20), strings.Repeat("c", 20), "***"},
		{"mixed case auth header", "AuThOrIzAtIoN: Bearer mixed-secret ok", "mixed-secret", "AuThOrIzAtIoN: ***"},
		{"mixed case sops ref", "read SoPs://sec/file.yaml#k done", "file.yaml", "read *** done"},
		{"mixed case drey pat", "tok DrEy_PaT_mixed_tok_01", "mixed_tok_01", "tok ***"},
		{"mixed case age key", "AgE-sEcReT-kEy-1MIXEDTESTKEYEXAMPLE", "1MIXEDTESTKEYEXAMPLE", "***"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Patterns(tc.input)
			if strings.Contains(got, tc.leak) {
				t.Fatalf("Patterns(%q) leaked %q: got %q", tc.name, tc.leak, got)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("Patterns(%q) = %q, want substring %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestExpandedSecrets(t *testing.T) {
	t.Parallel()
	expanded := ExpandedSecrets("a/b+c:d", "", "a/b+c:d")
	joined := strings.Join(expanded, "\n")
	for _, want := range []string{"a/b+c:d", "a%2Fb+c%3Ad", "a%2Fb%2Bc%3Ad"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ExpandedSecrets missing %q in %q", want, joined)
		}
	}
	if len(expanded) != len(uniqueLongestFirst(expanded)) {
		t.Fatalf("ExpandedSecrets returned duplicates or empties: %v", expanded)
	}
}

func TestSanitizeURLErrorDoesNotCorruptShortPath(t *testing.T) {
	t.Parallel()
	rawURL := "https://hooks.example.com/a?token=supersecret"
	msg := "POST " + rawURL + " failed while handling /api/v1/hooks with key=val"
	got := SanitizeURLError(msg, rawURL, "val")
	if strings.Contains(got, "supersecret") || strings.Contains(got, "/a?token") {
		t.Fatalf("SanitizeURLError leaked URL secret: %q", got)
	}
	if !strings.Contains(got, "/api/v1/hooks") {
		t.Fatalf("SanitizeURLError corrupted unrelated path /api/v1/hooks: %q", got)
	}
	if !strings.Contains(got, "https://hooks.example.com") {
		t.Fatalf("SanitizeURLError dropped origin: %q", got)
	}
	if strings.Contains(got, "key=val") {
		t.Fatalf("SanitizeURLError leaked explicit secret: %q", got)
	}
}

func TestSanitizeURLErrorStripsUserinfoAndStandaloneQuery(t *testing.T) {
	t.Parallel()
	rawURL := "https://user:pass@hooks.example.com/webhook/path?sig=deadbeef1234"
	msg := "request failed: " + rawURL + " query=sig=deadbeef1234"
	got := SanitizeURLError(msg, rawURL)
	for _, leak := range []string{"user:pass", "webhook/path", "deadbeef1234"} {
		if strings.Contains(got, leak) {
			t.Fatalf("SanitizeURLError leaked %q: %q", leak, got)
		}
	}
	if !strings.Contains(got, "https://hooks.example.com") {
		t.Fatalf("SanitizeURLError missing origin: %q", got)
	}
}

func TestSanitizeURLErrorPasswordWithAtSign(t *testing.T) {
	t.Parallel()
	rawURL := "https://user:p@ss@hooks.example.com/hook/secret?k=1"
	msg := "POST https://alt:x@y@hooks.example.com/other/path?k=2 failed"
	got := SanitizeURLError(msg, rawURL)
	for _, leak := range []string{"alt:x@y", "other/path", "k=2"} {
		if strings.Contains(got, leak) {
			t.Fatalf("SanitizeURLError leaked %q: %q", leak, got)
		}
	}
	if !strings.Contains(got, "https://hooks.example.com") {
		t.Fatalf("SanitizeURLError missing origin: %q", got)
	}
}

func TestErrorPreservesUnwrap(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("boom with my-secret")
	wrapped := Error(sentinel, "my-secret")
	if wrapped == nil {
		t.Fatal("Error returned nil")
	}
	if strings.Contains(wrapped.Error(), "my-secret") {
		t.Fatalf("Error leaked secret: %q", wrapped.Error())
	}
	if !errors.Is(wrapped, sentinel) {
		t.Fatal("Error broke errors.Is traversal")
	}
	clean := errors.New("plain error")
	if Error(clean, "other") != clean {
		t.Fatal("Error unnecessarily wrapped clean error")
	}
	if Error(nil, "x") != nil {
		t.Fatal("Error(nil) != nil")
	}
}
