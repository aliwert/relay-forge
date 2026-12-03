package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type sequenceResolver struct {
	addresses []string
	calls     atomic.Int64
}

func (r *sequenceResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	index := int(r.calls.Add(1)) - 1
	if index >= len(r.addresses) {
		index = len(r.addresses) - 1
	}
	return []net.IPAddr{{IP: net.ParseIP(r.addresses[index])}}, nil
}

func TestBlockedDestinationIsNotDialed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	var dials atomic.Int64
	resolver := &staticResolver{address: net.ParseIP("169.254.169.254")}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("should not dial")
	}
	sender := NewSenderWithDeps(time.Second, 64, true, resolver, dial)

	result, err := sender.Send(context.Background(), "http://public.example/latest/meta-data", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if result.ErrorCode != ErrorBlockedDestination {
		t.Errorf("error code = %q, want blocked_destination", result.ErrorCode)
	}
	if dials.Load() != 0 {
		t.Errorf("blocked destination was dialed %d times", dials.Load())
	}
}

func TestDNSRebindingCannotBypassValidation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	resolver := &sequenceResolver{addresses: []string{"93.184.216.34", "127.0.0.1"}}
	var dials atomic.Int64
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		dials.Add(1)
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	sender := NewSenderWithDeps(time.Second, 64, true, resolver, dial)

	first, err := sender.Send(context.Background(), "http://public.example/hook", []byte(`{}`), nil)
	if err != nil || first.StatusCode != 200 {
		t.Fatalf("first send = %+v, %v", first, err)
	}
	second, err := sender.Send(context.Background(), "http://public.example/hook", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("second Send: %v", err)
	}
	if second.ErrorCode != ErrorBlockedDestination {
		t.Errorf("second error code = %q, want blocked_destination", second.ErrorCode)
	}
	if resolver.calls.Load() != 2 {
		t.Errorf("resolver calls = %d, want one per send", resolver.calls.Load())
	}
	if dials.Load() != 1 {
		t.Errorf("dial calls = %d, want 1; blocked lookup must not dial", dials.Load())
	}
}

func TestAmbientProxyIsIgnored(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	sender := testSender(t, server, time.Second, 64, nil)
	result, err := sender.Send(context.Background(), "http://public.example/hook", []byte(`{}`), nil)
	if err != nil || result.StatusCode != 200 {
		t.Fatalf("proxy-configured send = %+v, %v", result, err)
	}
}

func TestRedirectToMetadataIsNotFollowed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://169.254.169.254/latest/meta-data/")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()

	sender := testSender(t, server, time.Second, 64, nil)
	result, err := sender.Send(context.Background(), "http://public.example/redirect", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if result.StatusCode != http.StatusFound || result.ErrorCode != ErrorRedirect {
		t.Errorf("redirect result = %+v, want 302 with redirect error", result)
	}
}
