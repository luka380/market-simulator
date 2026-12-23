package protocol

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

// callbackTimeout limits a whole call to another system, from looking up the
// name to reading the last byte of the answer.
const callbackTimeout = 10 * time.Second

// ErrAddressNotAllowed means that a bank gave an address inside a network that
// the simulator must not reach on its behalf.
var ErrAddressNotAllowed = errors.New("address is not allowed for calls to other systems")

// reservedPrefixes are not covered by the methods of netip.Addr. Some of the
// IPv6 ones carry an IPv4 address inside, which could be a private one.
var reservedPrefixes = parsePrefixes(
	"0.0.0.0/8",           // this network
	"100.64.0.0/10",       // carrier-grade NAT, also used by cloud metadata services
	"168.63.129.16/32",    // Azure platform service
	"192.0.0.0/24",        // protocol assignments
	"192.0.2.0/24",        // documentation
	"192.88.99.0/24",      // 6to4 relays
	"198.18.0.0/15",       // benchmarks
	"198.51.100.0/24",     // documentation
	"203.0.113.0/24",      // documentation
	"240.0.0.0/4",         // reserved, broadcast
	"2001::/23",           // protocol assignments, Teredo
	"2001:db8::/32",       // documentation
	"2002::/16",           // 6to4
	"3fff::/20",           // documentation
	"fd00:ec2::254/128",   // AWS metadata service
	"fd20:ce::254/128",    // Google Cloud metadata service
	"fd00:42::42/128",     // Scaleway metadata service
	"fd00:c1::a9fe:0/112", // Oracle Cloud metadata service
)

// publicIPv6 is the only IPv6 range from which public addresses are given out.
var publicIPv6 = netip.MustParsePrefix("2000::/3")

func parsePrefixes(texts ...string) []netip.Prefix {
	prefixes := make([]netip.Prefix, len(texts))
	for i, text := range texts {
		prefixes[i] = netip.MustParsePrefix(text)
	}
	return prefixes
}

// addressAllowed reports whether the simulator may connect to an address that a
// bank chose. allowPrivate adds loopback and private networks, but not
// link-local addresses or cloud metadata services.
func addressAllowed(addr netip.Addr, allowPrivate bool) bool {
	addr = addr.Unmap().WithZone("")
	for _, prefix := range reservedPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	if addr.IsLoopback() || addr.IsPrivate() {
		return allowPrivate
	}
	return addr.IsGlobalUnicast() && (addr.Is4() || publicIPv6.Contains(addr))
}

// NewHTTPClient returns the client for every call to an address that came from
// a bank. The address is checked when the connection is opened, after the name
// was resolved, so a name that points or later moves to an internal address is
// refused too. Redirects are not followed.
func NewHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: callbackTimeout / 2,
		Control: func(_, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)
			if err != nil || !addressAllowed(target.Addr(), allowPrivate) {
				return fmt.Errorf("%w: %s", ErrAddressNotAllowed, address)
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: callbackTimeout,
		// No Proxy: a proxy would connect to the address instead of this check.
		Transport: &http.Transport{
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: callbackTimeout / 2,
			MaxIdleConns:        20,
			IdleConnTimeout:     30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// IsHTTPURL reports whether text is an absolute http or https address.
func IsHTTPURL(text string) bool {
	u, err := url.Parse(text)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
