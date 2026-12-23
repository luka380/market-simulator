package protocol

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOnlyPublicAddressesAreAllowed(t *testing.T) {
	for _, group := range []struct {
		public, private bool // allowed normally, and with private addresses on
		addresses       string
	}{
		{true, true, "1.1.1.1 8.8.8.8 172.15.0.1 172.32.0.1 2606:4700:4700::1111 ::ffff:8.8.8.8"},
		{false, true, "127.0.0.1 127.9.9.9 ::1 10.0.0.1 172.16.0.1 172.31.255.255 192.168.1.1 fd12::1 ::ffff:127.0.0.1 ::ffff:10.0.0.1"},
		{false, false, "169.254.169.254 169.254.1.1 fe80::1 fe80::1%en0 ::ffff:169.254.169.254 100.100.100.200 168.63.129.16 fd00:ec2::254 " +
			"0.0.0.0 0.1.2.3 :: 224.0.0.1 ff02::1 240.0.0.1 255.255.255.255 ::127.0.0.1 " +
			"64:ff9b::7f00:1 64:ff9b:1::a00:1 2002:7f00:1::1 2001::1 fec0::1"},
	} {
		for text := range strings.FieldsSeq(group.addresses) {
			addr := netip.MustParseAddr(text)
			if got := addressAllowed(addr, false); got != group.public {
				t.Errorf("%s: allowed = %v, want %v", text, got, group.public)
			}
			if got := addressAllowed(addr, true); got != group.private {
				t.Errorf("%s with private addresses on: allowed = %v, want %v", text, got, group.private)
			}
		}
	}
}

// localServer counts the requests that reach a server on this machine.
func localServer(t *testing.T, handler http.HandlerFunc) (url string, calls *atomic.Int32) {
	calls = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, calls
}

func TestInternalAddressesAreRefusedWhenConnecting(t *testing.T) {
	url, calls := localServer(t, func(http.ResponseWriter, *http.Request) {})
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(url, "http://"))
	client := NewHTTPClient(false)
	// "localhost" is a name, so only a check after the lookup can refuse it.
	for _, host := range []string{"127.0.0.1", "localhost", "[::ffff:127.0.0.1]", "0.0.0.0"} {
		err := NewClient(client, "http://"+host+":"+port, "key").DeliverStock(ReceiveStockRequest{})
		if err == nil {
			t.Errorf("%s: the call went through", host)
		}
		if (host == "127.0.0.1" || host == "localhost") && !errors.Is(err, ErrAddressNotAllowed) {
			t.Errorf("%s: err = %v, want ErrAddressNotAllowed", host, err)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("%d requests reached the internal server", calls.Load())
	}
}

func TestEnvironmentProxyIsNotUsed(t *testing.T) {
	if NewHTTPClient(false).Transport.(*http.Transport).Proxy != nil {
		t.Error("calls would go through a proxy, which hides the real address")
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	inner, innerCalls := localServer(t, func(http.ResponseWriter, *http.Request) {})
	outer, outerCalls := localServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, inner, http.StatusTemporaryRedirect)
	})
	// Even where private addresses are allowed: a redirect would take the
	// protocol key to another host.
	err := NewClient(NewHTTPClient(true), outer, "key").DeliverStock(ReceiveStockRequest{})
	if err == nil || outerCalls.Load() != 1 || innerCalls.Load() != 0 {
		t.Errorf("err = %v, calls: first server %d, redirect target %d", err, outerCalls.Load(), innerCalls.Load())
	}
}

func TestSlowCounterpartyTimesOut(t *testing.T) {
	release := make(chan struct{})
	url, _ := localServer(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	client := NewHTTPClient(true)
	if client.Timeout != callbackTimeout {
		t.Fatalf("timeout = %s, want %s", client.Timeout, callbackTimeout)
	}
	client.Timeout = 50 * time.Millisecond
	if err := NewClient(client, url, "").DeliverStock(ReceiveStockRequest{}); err == nil {
		t.Error("a call without an answer succeeded")
	}
}

func TestCallbackAddressMustBeHTTP(t *testing.T) {
	for text, want := range map[string]bool{
		"http://bank:8080/protocol": true, "https://bank.example": true,
		"": false, "bank.example": false, "file:///etc/passwd": false, "gopher://bank": false, "//bank": false, "http://": false,
	} {
		if got := IsHTTPURL(text); got != want {
			t.Errorf("IsHTTPURL(%q) = %v, want %v", text, got, want)
		}
	}
}
