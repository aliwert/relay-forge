package outbound

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aliwert/relay-forge/internal/netpolicy"
)

const (
	ErrorBlockedDestination = "blocked_destination"
	ErrorInvalidDestination = "invalid_destination"
	ErrorResolutionFailed   = "resolution_failed"
	ErrorRedirect           = "redirect"
	ErrorTimeout            = "timeout"
	ErrorCancelled          = "cancelled"
	ErrorNetwork            = "network_error"
	ErrorRead               = "read_error"
	ErrorResponseTooLarge   = "response_too_large"
	ErrorInvalidURL         = "invalid_url"
)

type Result struct {
	StatusCode int
	Excerpt    []byte
	ErrorCode  string
	Duration   time.Duration
	RetryAfter time.Duration
}

type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

type Sender struct {
	timeout    time.Duration
	maxExcerpt int64
	allowHTTP  bool
	resolver   netpolicy.Resolver
	dial       DialFunc
}

func NewSender(timeout time.Duration, maxExcerpt int64, allowHTTP ...bool) *Sender {
	enabled := len(allowHTTP) > 0 && allowHTTP[0]
	return NewSenderWithDeps(timeout, maxExcerpt, enabled, net.DefaultResolver, nil)
}

func NewSenderWithDeps(timeout time.Duration, maxExcerpt int64, allowHTTP bool, resolver netpolicy.Resolver, dial DialFunc) *Sender {
	return &Sender{
		timeout:    timeout,
		maxExcerpt: maxExcerpt,
		allowHTTP:  allowHTTP,
		resolver:   resolver,
		dial:       dial,
	}
}

func (s *Sender) Send(ctx context.Context, rawURL string, body []byte, headers http.Header) (Result, error) {
	start := time.Now()
	result := Result{}

	destination, err := netpolicy.Validate(ctx, rawURL, s.allowHTTP, s.resolver)
	if err != nil {
		result.ErrorCode = classifyDestinationError(err)
		result.Duration = time.Since(start)
		return result, nil
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		result.ErrorCode = ErrorInvalidURL
		result.Duration = time.Since(start)
		return result, nil
	}
	request.Host = destination.URL.Host
	request.Header.Set("Content-Type", "application/json")
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}

	transport := &http.Transport{
		Proxy:                 nil,
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   s.timeout,
		ResponseHeaderTimeout: s.timeout,
		ExpectContinueTimeout: time.Second,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return s.dialContext(ctx, network, destination)
		},
	}
	if destination.Scheme == "https" {
		transport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: destination.Hostname,
		}
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   s.timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	response, err := client.Do(request)
	if err != nil {
		result.ErrorCode = classifyError(ctx, err)
		result.Duration = time.Since(start)
		return result, nil
	}
	defer response.Body.Close()

	result.StatusCode = response.StatusCode
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusServiceUnavailable {
		result.RetryAfter = parseRetryAfter(response.Header.Get("Retry-After"), time.Now())
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		result.ErrorCode = ErrorRedirect
	}
	excerpt, err := io.ReadAll(io.LimitReader(response.Body, s.maxExcerpt+1))
	if err != nil {
		result.ErrorCode = ErrorRead
		result.Duration = time.Since(start)
		return result, nil
	}
	if int64(len(excerpt)) > s.maxExcerpt {
		excerpt = excerpt[:s.maxExcerpt]
		if result.ErrorCode == "" {
			result.ErrorCode = ErrorResponseTooLarge
		}
	}
	result.Excerpt = excerpt
	result.Duration = time.Since(start)
	return result, nil
}

func (s *Sender) dialContext(ctx context.Context, network string, destination netpolicy.Destination) (net.Conn, error) {
	address := net.JoinHostPort(destination.IP.String(), destination.Port)
	if s.dial != nil {
		return s.dial(ctx, network, address)
	}
	return (&net.Dialer{Timeout: s.timeout}).DialContext(ctx, network, address)
}

func classifyDestinationError(err error) string {
	switch {
	case errors.Is(err, netpolicy.ErrBlockedDestination):
		return ErrorBlockedDestination
	case errors.Is(err, netpolicy.ErrResolutionFailed):
		return ErrorResolutionFailed
	default:
		return ErrorInvalidDestination
	}
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		if seconds > 86400 {
			seconds = 86400
		}
		return time.Duration(seconds) * time.Second
	}
	if parsed, err := http.ParseTime(value); err == nil {
		delay := parsed.Sub(now)
		if delay <= 0 {
			return 0
		}
		return delay
	}
	return 0
}

func classifyError(ctx context.Context, err error) string {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return ErrorCancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorTimeout
	}
	var urlError *url.Error
	if errors.As(err, &urlError) && urlError.Timeout() {
		return ErrorTimeout
	}
	return ErrorNetwork
}
