package outbound

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type staticResolver struct {
	address net.IP
	calls   atomic.Int64
}

func (r *staticResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	r.calls.Add(1)
	return []net.IPAddr{{IP: r.address}}, nil
}

func testSender(t *testing.T, server *httptest.Server, timeout time.Duration, maxExcerpt int64, resolver netpolicyResolver) *Sender {
	t.Helper()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	if resolver == nil {
		resolver = &staticResolver{address: net.ParseIP("93.184.216.34")}
	}
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: timeout}).DialContext(ctx, network, target.Host)
	}
	return NewSenderWithDeps(timeout, maxExcerpt, true, resolver, dial)
}

type netpolicyResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

func TestSenderOutcomes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/success":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case "/failure":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("err"))
		case "/redirect":
			w.Header().Set("Location", "/success")
			w.WriteHeader(http.StatusFound)
		case "/rate":
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/large":
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		}
	}))
	defer server.Close()

	sender := testSender(t, server, time.Second, 16, nil)
	publicURL := "http://public.example"
	tests := []struct {
		path       string
		statusCode int
		errorCode  string
		excerpt    string
	}{
		{"/success", 200, "", "ok"},
		{"/failure", 500, "", "err"},
		{"/redirect", 302, ErrorRedirect, ""},
		{"/large", 200, ErrorResponseTooLarge, strings.Repeat("x", 16)},
		{"/rate", 429, "", ""},
	}
	for _, test := range tests {
		result, err := sender.Send(context.Background(), publicURL+test.path, []byte(`{}`), nil)
		if err != nil {
			t.Fatalf("Send(%s): %v", test.path, err)
		}
		if result.StatusCode != test.statusCode || result.ErrorCode != test.errorCode || string(result.Excerpt) != test.excerpt {
			t.Errorf("Send(%s) = %+v, want status %d code %q excerpt %q", test.path, result, test.statusCode, test.errorCode, test.excerpt)
		}
		if result.Duration <= 0 {
			t.Errorf("Send(%s) duration = %v, want positive", test.path, result.Duration)
		}
		if test.path == "/rate" && result.RetryAfter != 7*time.Second {
			t.Errorf("Retry-After = %s, want 7s", result.RetryAfter)
		}
	}

	shortSender := testSender(t, server, 30*time.Millisecond, 16, nil)
	result, err := shortSender.Send(context.Background(), publicURL+"/slow", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("timeout Send: %v", err)
	}
	if result.ErrorCode != ErrorTimeout {
		t.Errorf("timeout error code = %q, want timeout", result.ErrorCode)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err = sender.Send(ctx, publicURL+"/success", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("cancelled Send: %v", err)
	}
	if result.ErrorCode != ErrorCancelled {
		t.Errorf("cancelled error code = %q, want cancelled", result.ErrorCode)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	if got := parseRetryAfter("5", now); got != 5*time.Second {
		t.Errorf("seconds form = %s, want 5s", got)
	}
	httpDate := now.Add(3 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(httpDate, now); got != 3*time.Second {
		t.Errorf("date form = %s, want 3s", got)
	}
	if got := parseRetryAfter("not-a-date", now); got != 0 {
		t.Errorf("invalid value = %s, want 0", got)
	}
	if got := parseRetryAfter("0", now); got != 0 {
		t.Errorf("zero value = %s, want 0", got)
	}
}
