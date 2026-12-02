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
)

type Result struct {
	StatusCode int
	Excerpt    []byte
	ErrorCode  string
	Duration   time.Duration
	RetryAfter time.Duration
}

type Sender struct {
	client     *http.Client
	maxExcerpt int64
}

func NewSender(timeout time.Duration, maxExcerpt int64) *Sender {
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   4,
	}
	return &Sender{
		client: &http.Client{
			Timeout:   timeout,
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxExcerpt: maxExcerpt,
	}
}

func (s *Sender) Send(ctx context.Context, rawURL string, body []byte, headers http.Header) (Result, error) {
	start := time.Now()
	result := Result{}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		result.ErrorCode = "invalid_url"
		result.Duration = time.Since(start)
		return result, nil
	}
	request.Header.Set("Content-Type", "application/json")
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}

	response, err := s.client.Do(request)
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
		result.ErrorCode = "redirect"
	}
	excerpt, err := io.ReadAll(io.LimitReader(response.Body, s.maxExcerpt+1))
	if err != nil {
		result.ErrorCode = "read_error"
		result.Duration = time.Since(start)
		return result, nil
	}
	if int64(len(excerpt)) > s.maxExcerpt {
		excerpt = excerpt[:s.maxExcerpt]
		if result.ErrorCode == "" {
			result.ErrorCode = "response_too_large"
		}
	}
	result.Excerpt = excerpt
	result.Duration = time.Since(start)
	return result, nil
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
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var urlError *url.Error
	if errors.As(err, &urlError) && urlError.Timeout() {
		return "timeout"
	}
	return "network_error"
}
