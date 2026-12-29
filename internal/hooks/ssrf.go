package hooks

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
)

// EnvAllowedHosts configures which destination addresses generic HTTP hooks
// may dial. The default is "external"; "loopback" additionally permits
// loopback addresses for local smoke/e2e targets. Unknown values fail closed to
// "external" and are reported by the caller so it can log a warning.
const EnvAllowedHosts = "DREY_HOOK_ALLOWED_HOSTS"

// AllowedHosts is the hook egress policy.
type AllowedHosts string

const (
	// AllowedHostsExternal permits only public (non-private, non-loopback,
	// non-link-local, non-unspecified, non-multicast) destinations.
	AllowedHostsExternal AllowedHosts = "external"
	// AllowedHostsLoopback permits loopback destinations in addition to public
	// destinations. Metadata/link-local addresses remain blocked.
	AllowedHostsLoopback AllowedHosts = "loopback"
)

// ParseAllowedHosts parses DREY_HOOK_ALLOWED_HOSTS. An empty value selects the
// default "external" mode. Any unknown value fails closed to "external" and
// reports ok=false.
func ParseAllowedHosts(raw string) (mode AllowedHosts, err error) {
	switch strings.TrimSpace(raw) {
	case "", string(AllowedHostsExternal):
		return AllowedHostsExternal, nil
	case string(AllowedHostsLoopback):
		return AllowedHostsLoopback, nil
	default:
		return AllowedHostsExternal, fmt.Errorf("%v is not recognized; failing closed to %q", raw, AllowedHostsExternal)
	}
}

// AllowedHostsFromEnv resolves DREY_HOOK_ALLOWED_HOSTS using getenv (nil uses
// os.Getenv). The boolean is false when an unknown value was configured; the
// returned mode has already failed closed to "external".
func AllowedHostsFromEnv(getenv func(string) string) (AllowedHosts, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	return ParseAllowedHosts(getenv(EnvAllowedHosts))
}

// Address ranges that are denied in every mode. 169.254.0.0/16 contains cloud
// metadata endpoints and fe80::/10 is IPv6 link-local. IPv4-mapped IPv6 forms
// are unmapped before these checks.
var alwaysBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
}

// Ranges denied unless the mode explicitly permits loopback. Loopback is only
// exempted in AllowedHostsLoopback mode.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

func normalizeAllowedHosts(mode AllowedHosts) AllowedHosts {
	if mode == AllowedHostsLoopback {
		return AllowedHostsLoopback
	}
	return AllowedHostsExternal
}

// validateDialIP applies the SSRF egress policy to one resolved IP address.
func validateDialIP(mode AllowedHosts, addr netip.Addr) error {
	if !addr.IsValid() {
		return ErrBlockedHost
	}
	// Unmap ::ffff:a.b.c.d to IPv4 and discard any IPv6 zone identifier so
	// mapped/decorated forms cannot bypass the prefix checks.
	addr = addr.Unmap().WithZone("")
	for _, prefix := range alwaysBlockedPrefixes {
		if prefix.Contains(addr) {
			return fmt.Errorf("%w: link-local or metadata address", ErrBlockedHost)
		}
	}
	if normalizeAllowedHosts(mode) == AllowedHostsLoopback && addr.IsLoopback() {
		return nil
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return fmt.Errorf("%w: private, loopback, or special-use address", ErrBlockedHost)
		}
	}
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsUnspecified() ||
		addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || !addr.IsGlobalUnicast() {
		return fmt.Errorf("%w: destination address is not public", ErrBlockedHost)
	}
	return nil
}

// ValidateHostEgress applies the egress policy to a configured hostname or IP
// literal without performing DNS resolution. It is used for config-time
// validation of notification hook targets; runtime dials still validate every
// resolved IP through net.Dialer.Control.
func ValidateHostEgress(mode AllowedHosts, host string) error {
	trimmed := strings.TrimSpace(host)
	trimmed = strings.TrimPrefix(strings.TrimSuffix(trimmed, "]"), "[")
	if trimmed == "" {
		return fmt.Errorf("%w: host is empty", ErrBlockedHost)
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return validateDialIP(mode, addr)
	}
	lower := strings.ToLower(strings.TrimSuffix(trimmed, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		if normalizeAllowedHosts(mode) == AllowedHostsLoopback {
			return nil
		}
		return fmt.Errorf("%w: loopback hostname", ErrBlockedHost)
	}
	return nil
}

// validateDialAddress parses a net.Dialer address ("ip:port") and applies the
// egress policy. Unparseable addresses fail closed.
func validateDialAddress(mode AllowedHosts, address string) error {
	host := address
	if parsedHost, _, err := net.SplitHostPort(address); err == nil {
		host = parsedHost
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if idx := strings.LastIndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: dial address is not an IP literal", ErrBlockedHost)
	}
	return validateDialIP(mode, addr)
}

// dialControl returns the net.Dialer.Control hook that validates every IP the
// resolver selected at dial time. This closes the DNS-rebinding window between
// URL validation and connection establishment.
func dialControl(mode AllowedHosts) func(network, address string, conn syscall.RawConn) error {
	mode = normalizeAllowedHosts(mode)
	return func(_, address string, _ syscall.RawConn) error {
		return validateDialAddress(mode, address)
	}
}
