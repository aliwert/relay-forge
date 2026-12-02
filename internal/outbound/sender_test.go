package outbound

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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

	sender := NewSender(time.Second, 16)
	tests := []struct {
		path       string
		statusCode int
		errorCode  string
		excerpt    string
	}{
		{"/success", 200, "", "ok"},
		{"/failure", 500, "", "err"},
		{"/redirect", 302, "redirect", ""},
		{"/large", 200, "response_too_large", strings.Repeat("x", 16)},
	}
	for _, test := range tests {
		result, err := sender.Send(context.Background(), server.URL+test.path, []byte(`{}`), nil)
		if err != nil {
			t.Fatalf("Send(%s): %v", test.path, err)
		}
		if result.StatusCode != test.statusCode || result.ErrorCode != test.errorCode || string(result.Excerpt) != test.excerpt {
			t.Errorf("Send(%s) = %+v, want status %d code %q excerpt %q", test.path, result, test.statusCode, test.errorCode, test.excerpt)
		}
		if result.Duration <= 0 {
			t.Errorf("Send(%s) duration = %v, want positive", test.path, result.Duration)
		}
	}

	shortSender := NewSender(30*time.Millisecond, 16)
	result, err := shortSender.Send(context.Background(), server.URL+"/slow", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("timeout Send: %v", err)
	}
	if result.ErrorCode != "timeout" {
		t.Errorf("timeout error code = %q, want timeout", result.ErrorCode)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err = sender.Send(ctx, server.URL+"/success", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("cancelled Send: %v", err)
	}
	if result.ErrorCode != "cancelled" {
		t.Errorf("cancelled error code = %q, want cancelled", result.ErrorCode)
	}
}
