package delivery

import (
	"math/rand/v2"
	"time"
)

type RandomFunc func() float64

type RetryPolicy struct {
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	MaxAttempts int
	Random      RandomFunc
	Now         func() time.Time
}

func NewRetryPolicy(baseDelay, maxDelay time.Duration, maxAttempts int) RetryPolicy {
	return RetryPolicy{
		BaseDelay:   baseDelay,
		MaxDelay:    maxDelay,
		MaxAttempts: maxAttempts,
		Random:      rand.Float64,
		Now:         time.Now,
	}
}

func (p RetryPolicy) Backoff(attempt int) time.Duration {
	cap := p.BaseDelay
	for i := 1; i < attempt && cap < p.MaxDelay; i++ {
		if cap > p.MaxDelay/2 {
			cap = p.MaxDelay
			break
		}
		cap *= 2
	}
	if cap > p.MaxDelay {
		cap = p.MaxDelay
	}
	random := p.Random
	if random == nil {
		random = rand.Float64
	}
	delay := time.Duration(random() * float64(cap))
	if delay < 0 {
		return 0
	}
	if delay > cap {
		return cap
	}
	return delay
}

func (p RetryPolicy) IsRetryable(outcome Outcome) bool {
	if outcome.Outcome != OutcomeFailure {
		return false
	}
	switch outcome.ErrorCode {
	case ErrorTimeout, ErrorNetwork, ErrorRateLimited, ErrorRetryableStatus:
		return true
	default:
		return false
	}
}

func (p RetryPolicy) Plan(outcome Outcome, attempt int) (string, time.Time) {
	if outcome.Outcome == OutcomeSuccess {
		return StateDelivered, time.Time{}
	}
	if !p.IsRetryable(outcome) || attempt >= p.MaxAttempts {
		return StateDeadLettered, time.Time{}
	}
	delay := p.Backoff(attempt)
	if outcome.RetryAfter > 0 {
		delay = outcome.RetryAfter
		if delay > p.MaxDelay {
			delay = p.MaxDelay
		}
	}
	now := p.Now
	if now == nil {
		now = time.Now
	}
	return StateRetryWait, now().UTC().Add(delay)
}
