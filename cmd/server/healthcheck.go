package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// healthcheckTimeout bounds the single local health probe.
const healthcheckTimeout = 5 * time.Second

// runHealthcheckCommand implements `drey-server healthcheck [--addr <addr|url>]`.
// It reads --addr, then DREY_LISTEN_ADDR, then DREY_LISTEN, falling back to
// the default listen address. It never starts the server and never depends on
// curl/wget.
func runHealthcheckCommand(ctx context.Context, args []string, getenv func(string) string) error {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	rawAddr := strings.TrimSpace(getenv("DREY_LISTEN_ADDR"))
	if rawAddr == "" {
		rawAddr = strings.TrimSpace(getenv("DREY_LISTEN"))
	}
	if rawAddr == "" {
		rawAddr = defaultListen
	}
	fs := flag.NewFlagSet("drey-server healthcheck", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&rawAddr, "addr", rawAddr, "listen address or full http(s) health URL")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	if fs.NArg() != 0 {
		return errors.New("usage: drey-server healthcheck [--addr <addr|url>]")
	}
	return runHealthcheck(ctx, rawAddr, healthcheckTimeout)
}

func runHealthcheck(ctx context.Context, rawAddr string, timeout time.Duration) error {
	target, err := healthcheckTarget(rawAddr)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = healthcheckTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		// Do not echo the target or raw address: they may originate from env.
		return errors.New("healthcheck: could not create request")
	}
	client := &http.Client{
		Timeout: timeout,
		// Treat redirects as non-200 failures rather than following them to an
		// arbitrary target that might return 200.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return errors.New("healthcheck: request timed out")
		}
		if errors.Is(err, context.Canceled) || errors.Is(reqCtx.Err(), context.Canceled) {
			return errors.New("healthcheck: request canceled")
		}
		return errors.New("healthcheck: request failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: unexpected HTTP status %d", resp.StatusCode)
	}
	return nil
}

// healthcheckTarget resolves a listen address or full http(s) URL to the local
// /healthz probe URL. Wildcard/unspecified hosts map to 127.0.0.1. Errors never
// include the supplied raw address.
func healthcheckTarget(rawAddr string) (string, error) {
	value := strings.TrimSpace(rawAddr)
	if value == "" {
		return "", errors.New("healthcheck: listen address must not be empty")
	}
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil || parsed == nil || parsed.Host == "" || parsed.Hostname() == "" {
			return "", errors.New("healthcheck: invalid health URL")
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return "", errors.New("healthcheck: health URL must use http or https")
		}
		if parsed.User != nil {
			return "", errors.New("healthcheck: health URL must not embed credentials")
		}
		if parsed.Path == "" || parsed.Path == "/" {
			parsed.Path = "/healthz"
		}
		return parsed.String(), nil
	}
	for i := 0; i < len(value); i++ {
		if value[i] <= ' ' || value[i] == 0x7f {
			return "", errors.New("healthcheck: invalid listen address")
		}
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil || strings.TrimSpace(port) == "" {
		return "", errors.New("healthcheck: invalid listen address")
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", errors.New("healthcheck: invalid listen port")
	}
	targetHost := strings.TrimSpace(host)
	switch {
	case targetHost == "", strings.EqualFold(targetHost, "localhost"):
		targetHost = "127.0.0.1"
	default:
		if ip := net.ParseIP(targetHost); ip != nil && ip.IsUnspecified() {
			targetHost = "127.0.0.1"
		}
	}
	u := &url.URL{Scheme: "http", Host: net.JoinHostPort(targetHost, port), Path: "/healthz"}
	return u.String(), nil
}
