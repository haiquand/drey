package hooks

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseAllowedHostsDefaultsAndRejectsUnknown(t *testing.T) {
	cases := []struct {
		raw     string
		want    AllowedHosts
		wantErr bool
	}{
		{"", AllowedHostsExternal, false},
		{"external", AllowedHostsExternal, false},
		{"loopback", AllowedHostsLoopback, false},
		{" loopback ", AllowedHostsLoopback, false},
		{"LOOPBACK", AllowedHostsExternal, true},
		{"bogus", AllowedHostsExternal, true},
	}
	for _, tc := range cases {
		got, err := ParseAllowedHosts(tc.raw)
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Fatalf("ParseAllowedHosts(%q) = (%q, %v), want (%q, wantErr=%v)", tc.raw, got, err, tc.want, tc.wantErr)
		}
	}

	mode, err := AllowedHostsFromEnv(func(string) string { return "" })
	if mode != AllowedHostsExternal || err != nil {
		t.Fatalf("AllowedHostsFromEnv(unset) = %q, %v; want external/nil", mode, err)
	}
	mode, err = AllowedHostsFromEnv(func(key string) string {
		if key == EnvAllowedHosts {
			return "loopback"
		}
		return ""
	})
	if mode != AllowedHostsLoopback || err != nil {
		t.Fatalf("AllowedHostsFromEnv(loopback) = %q, %v", mode, err)
	}
	mode, err = AllowedHostsFromEnv(func(string) string { return "unknown" })
	if mode != AllowedHostsExternal || err == nil {
		t.Fatalf("AllowedHostsFromEnv(unknown) = %q, %v; want external/error", mode, err)
	}
}

func TestValidateDialIPBlocksInternalAndAlwaysBlocksMetadata(t *testing.T) {
	externalBlocked := []string{
		"127.0.0.1", "127.8.9.10", "::1", "::ffff:127.0.0.1",
		"10.0.0.1", "172.16.0.1", "192.168.1.1", "fc00::1", "fd12::1",
		"0.0.0.0", "::", "224.0.0.1", "ff02::1",
	}
	for _, raw := range externalBlocked {
		addr := netip.MustParseAddr(raw)
		if err := validateDialIP(AllowedHostsExternal, addr); err == nil || !errors.Is(err, ErrBlockedHost) {
			t.Fatalf("external validateDialIP(%s) error = %v, want ErrBlockedHost", raw, err)
		}
	}
	alwaysBlocked := []string{
		"169.254.169.254", "169.254.0.1", "::ffff:169.254.169.254",
		"fe80::1", "fe80::1%eth0", "febf::1", "::ffff:10.0.0.1",
	}
	for _, raw := range alwaysBlocked {
		addr := netip.MustParseAddr(raw)
		for _, mode := range []AllowedHosts{AllowedHostsExternal, AllowedHostsLoopback} {
			if err := validateDialIP(mode, addr); err == nil || !errors.Is(err, ErrBlockedHost) {
				t.Fatalf("%s validateDialIP(%s) error = %v, want ErrBlockedHost", mode, raw, err)
			}
		}
	}
	for _, raw := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1", "8.8.8.8", "2001:4860:4860::8888"} {
		addr := netip.MustParseAddr(raw)
		if err := validateDialIP(AllowedHostsLoopback, addr); err != nil {
			t.Fatalf("loopback validateDialIP(%s) error = %v, want allowed", raw, err)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		addr := netip.MustParseAddr(raw)
		if err := validateDialIP(AllowedHostsExternal, addr); err != nil {
			t.Fatalf("external validateDialIP(%s) error = %v, want allowed", raw, err)
		}
	}
}

func TestValidateDialAddressParsesResolvedEndpoint(t *testing.T) {
	for _, address := range []string{
		"169.254.169.254:80",
		"[::ffff:169.254.169.254]:443",
		"[fe80::1%eth0]:443",
		"10.0.0.5:8080",
		"[::1]:8080",
		"not-an-ip:80",
		"169.254.169.254",
	} {
		if err := validateDialAddress(AllowedHostsExternal, address); err == nil {
			t.Fatalf("validateDialAddress(external, %q) succeeded, want blocked", address)
		}
	}
	if err := validateDialAddress(AllowedHostsLoopback, "127.0.0.1:8080"); err != nil {
		t.Fatalf("validateDialAddress(loopback, 127.0.0.1) error = %v", err)
	}
	if err := validateDialAddress(AllowedHostsLoopback, "[::1]:8080"); err != nil {
		t.Fatalf("validateDialAddress(loopback, ::1) error = %v", err)
	}
	if err := validateDialAddress(AllowedHostsLoopback, "169.254.169.254:80"); err == nil {
		t.Fatal("loopback mode accepted metadata address")
	}
}

func TestDispatcherSSRFModeBlocksAndAllowsLoopback(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	cfg := Config{URL: server.URL + "/hook", Method: MethodPost}

	external := NewDispatcher(nil, WithTimeout(time.Second))
	defer func() { _ = external.Close() }()
	if _, err := external.TestConfig(context.Background(), cfg, []byte("secret")); err == nil {
		t.Fatal("external mode allowed a loopback hook target")
	} else if !errors.Is(err, ErrBlockedHost) || !errors.Is(err, ErrTransport) {
		t.Fatalf("external mode error = %v, want ErrBlockedHost/ErrTransport", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("external mode reached loopback server %d times", requests.Load())
	}

	loopback := NewDispatcher(nil, WithAllowedHosts(AllowedHostsLoopback), WithTimeout(time.Second))
	defer func() { _ = loopback.Close() }()
	if _, err := loopback.TestConfig(context.Background(), cfg, []byte("secret")); err != nil {
		t.Fatalf("loopback mode TestConfig() error = %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("loopback mode requests = %d, want 1", requests.Load())
	}

	// Metadata is denied even in loopback mode, before any network traffic.
	metadataCfg := Config{URL: "http://169.254.169.254/latest/meta-data", Method: MethodGet}
	if _, err := loopback.TestConfig(context.Background(), metadataCfg, nil); err == nil || !errors.Is(err, ErrBlockedHost) {
		t.Fatalf("loopback metadata hook error = %v, want ErrBlockedHost", err)
	}
	privateCfg := Config{URL: "http://10.0.0.1:8080/hook", Method: MethodPost}
	for _, d := range []*Dispatcher{external, loopback} {
		if _, err := d.TestConfig(context.Background(), privateCfg, nil); err == nil || !errors.Is(err, ErrBlockedHost) {
			t.Fatalf("private hook error = %v, want ErrBlockedHost", err)
		}
	}
}

func TestDispatcherRefusesRedirects(t *testing.T) {
	var targetHits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			targetHits.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	d := NewDispatcher(nil, WithAllowedHosts(AllowedHostsLoopback), WithTimeout(time.Second))
	defer func() { _ = d.Close() }()
	_, err := d.TestConfig(context.Background(), Config{URL: server.URL + "/start", Method: MethodPost}, []byte("secret"))
	if err == nil || !errors.Is(err, ErrRedirectBlocked) || !errors.Is(err, ErrTransport) {
		t.Fatalf("redirect TestConfig() error = %v, want ErrRedirectBlocked/ErrTransport", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was followed %d times", targetHits.Load())
	}
}

type failingCustomTransport struct {
	calls atomic.Int64
}

func (f *failingCustomTransport) RoundTrip(*http.Request) (*http.Response, error) {
	f.calls.Add(1)
	return nil, errors.New("custom transport should not be called")
}

func TestCustomNonHTTPTransportFailsClosedAndTLSHooksAreCleared(t *testing.T) {
	custom := &failingCustomTransport{}
	d := NewDispatcher(nil, WithHTTPClient(&http.Client{Transport: custom}), WithAllowedHosts(AllowedHostsLoopback), WithTimeout(time.Second))
	defer func() { _ = d.Close() }()
	if _, err := d.TestConfig(context.Background(), Config{URL: "https://example.com/hook", Method: MethodPost}, nil); err == nil {
		t.Fatal("custom RoundTripper unexpectedly succeeded")
	} else if !errors.Is(err, ErrBlockedHost) || !errors.Is(err, ErrTransport) {
		t.Fatalf("custom RoundTripper error = %v, want ErrBlockedHost/ErrTransport", err)
	}
	if custom.calls.Load() != 0 {
		t.Fatalf("custom RoundTripper was called %d times, want 0", custom.calls.Load())
	}

	base := &http.Transport{
		Proxy: http.ProxyURL(mustParseURL(t, "http://proxy.invalid:3128")),
		DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("custom DialTLSContext should be cleared")
		},
		DialTLS: func(string, string) (net.Conn, error) {
			return nil, errors.New("custom DialTLS should be cleared")
		},
	}
	hardened, ok := newHardenedTransport(base, AllowedHostsExternal).(*http.Transport)
	if !ok || hardened == nil {
		t.Fatal("newHardenedTransport() did not return *http.Transport")
	}
	if hardened.Proxy != nil || hardened.DialTLS != nil || hardened.DialTLSContext != nil || hardened.DialContext == nil {
		t.Fatalf("hardened transport kept unsafe hooks: proxy=%v dialTLS=%v dialTLSContext=%v dialContext=%v",
			hardened.Proxy != nil, hardened.DialTLS != nil, hardened.DialTLSContext != nil, hardened.DialContext != nil)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v", raw, err)
	}
	return parsed
}

func TestDrainResponseBodyCapsAt4096(t *testing.T) {
	if drainResponseBody(strings.NewReader(strings.Repeat("a", maxResponseDrain))) {
		t.Fatal("body exactly at cap reported truncated")
	}
	if !drainResponseBody(strings.NewReader(strings.Repeat("a", maxResponseDrain+1))) {
		t.Fatal("body above cap was not reported truncated")
	}

	var wrote atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		n, _ := io.Copy(w, strings.NewReader(strings.Repeat("b", 1<<20)))
		wrote.Add(n)
	}))
	defer server.Close()
	d := NewDispatcher(nil, WithAllowedHosts(AllowedHostsLoopback), WithTimeout(2*time.Second))
	defer func() { _ = d.Close() }()
	if _, err := d.TestConfig(context.Background(), Config{URL: server.URL, Method: MethodGet}, nil); err != nil {
		t.Fatalf("large response TestConfig() error = %v", err)
	}
}

func TestDispatcherIgnoresAmbientHookAllowedHostsEnv(t *testing.T) {
	t.Setenv(EnvAllowedHosts, string(AllowedHostsLoopback))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	d := NewDispatcher(nil, WithTimeout(time.Second))
	defer func() { _ = d.Close() }()
	if _, err := d.TestConfig(context.Background(), Config{URL: server.URL, Method: MethodPost}, nil); err == nil || !errors.Is(err, ErrBlockedHost) {
		t.Fatalf("NewDispatcher without WithAllowedHosts obeyed ambient %s: error = %v, want ErrBlockedHost", EnvAllowedHosts, err)
	}
}
