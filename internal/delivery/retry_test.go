package delivery

import (
	"testing"
	"time"
)

func fixedPolicy(random float64, now time.Time) RetryPolicy {
	return RetryPolicy{
		BaseDelay:   time.Second,
		MaxDelay:    60 * time.Second,
		MaxAttempts: 12,
		Random:      func() float64 { return random },
		Now:         func() time.Time { return now },
	}
}

func TestBackoffFullJitter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if got := fixedPolicy(0.5, now).Backoff(1); got != 500*time.Millisecond {
		t.Errorf("attempt 1 backoff = %s, want 500ms", got)
	}
	if got := fixedPolicy(0.5, now).Backoff(4); got != 4*time.Second {
		t.Errorf("attempt 4 backoff = %s, want 4s", got)
	}
	if got := fixedPolicy(1, now).Backoff(20); got != 60*time.Second {
		t.Errorf("capped backoff = %s, want 60s", got)
	}
	if got := fixedPolicy(0, now).Backoff(3); got != 0 {
		t.Errorf("zero jitter backoff = %s, want 0", got)
	}
}

func TestRetryableClassification(t *testing.T) {
	policy := fixedPolicy(0.5, time.Unix(0, 0))
	retryable := []Outcome{
		{Outcome: OutcomeFailure, ErrorCode: ErrorTimeout},
		{Outcome: OutcomeFailure, ErrorCode: ErrorNetwork},
		{Outcome: OutcomeFailure, ErrorCode: ErrorRateLimited, StatusCode: 429},
		{Outcome: OutcomeFailure, ErrorCode: ErrorRetryableStatus, StatusCode: 503},
	}
	for _, outcome := range retryable {
		if !policy.IsRetryable(outcome) {
			t.Errorf("%+v should be retryable", outcome)
		}
	}
	terminal := []Outcome{
		{Outcome: OutcomeSuccess, StatusCode: 200},
		{Outcome: OutcomeFailure, ErrorCode: ErrorPermanentStatus, StatusCode: 404},
		{Outcome: OutcomeFailure, ErrorCode: ErrorRedirect, StatusCode: 302},
	}
	for _, outcome := range terminal {
		if policy.IsRetryable(outcome) {
			t.Errorf("%+v should be terminal", outcome)
		}
	}
}

func TestRetryPlan(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	policy := fixedPolicy(0.5, now)

	state, next := policy.Plan(Outcome{Outcome: OutcomeSuccess, StatusCode: 200}, 1)
	if state != StateDelivered || !next.IsZero() {
		t.Errorf("success plan = %q, %v", state, next)
	}

	failure := Outcome{Outcome: OutcomeFailure, ErrorCode: ErrorRateLimited, StatusCode: 429, RetryAfter: 5 * time.Second}
	state, next = policy.Plan(failure, 2)
	if state != StateRetryWait || !next.Equal(now.Add(5*time.Second)) {
		t.Errorf("Retry-After plan = %q, %v; want retry_wait at +5s", state, next)
	}

	failure.RetryAfter = 2 * time.Minute
	_, next = policy.Plan(failure, 2)
	if !next.Equal(now.Add(60 * time.Second)) {
		t.Errorf("capped Retry-After = %v, want +60s", next)
	}

	failure.RetryAfter = 0
	state, next = policy.Plan(failure, 3)
	if state != StateRetryWait || !next.Equal(now.Add(2*time.Second)) {
		t.Errorf("backoff plan = %q, %v; want retry_wait at +2s", state, next)
	}

	state, next = policy.Plan(failure, policy.MaxAttempts)
	if state != StateDeadLettered || !next.IsZero() {
		t.Errorf("max-attempt plan = %q, %v", state, next)
	}
}
