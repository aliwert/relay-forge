package delivery

import (
	"errors"
	"time"

	"github.com/aliwert/relay-forge/internal/outbound"
)

var (
	ErrStaleLease        = errors.New("lease token no longer matches")
	ErrInvalidTransition = errors.New("invalid delivery transition")
	ErrNotFound          = errors.New("delivery not found")
	ErrInvalidState      = errors.New("delivery state does not allow this operation")
)

const (
	StatePending      = "pending"
	StateRetryWait    = "retry_wait"
	StateLeased       = "leased"
	StateDelivered    = "delivered"
	StateDeadLettered = "dead_lettered"

	OutcomeSuccess = "success"
	OutcomeFailure = "failure"

	ErrorTimeout            = "timeout"
	ErrorNetwork            = "network_error"
	ErrorRateLimited        = "rate_limited"
	ErrorRetryableStatus    = "retryable_status"
	ErrorPermanentStatus    = "permanent_status"
	ErrorRedirect           = "redirect"
	ErrorResponseTooLarge   = "response_too_large"
	ErrorRead               = "read_error"
	ErrorInvalidURL         = "invalid_url"
	ErrorLeaseExpired       = "lease_expired"
	ErrorBlockedDestination = "blocked_destination"
	ErrorInvalidDestination = "invalid_destination"
	ErrorResolutionFailed   = "resolution_failed"
)

type Outcome struct {
	Outcome         string
	StatusCode      int
	ErrorCode       string
	ResponseExcerpt []byte
	Duration        time.Duration
	RetryAfter      time.Duration
	SecretVersion   int
}

func ValidTransition(from, to string) bool {
	switch from {
	case StatePending, StateRetryWait:
		return to == StateLeased
	case StateLeased:
		return to == StateDelivered || to == StateDeadLettered || to == StateRetryWait || to == StatePending
	case StateDeadLettered:
		return to == StatePending
	default:
		return false
	}
}

func Classify(result outbound.Result) Outcome {
	outcome := Outcome{
		StatusCode:      result.StatusCode,
		ResponseExcerpt: result.Excerpt,
		Duration:        result.Duration,
		ErrorCode:       result.ErrorCode,
		RetryAfter:      result.RetryAfter,
	}
	if result.ErrorCode != "" {
		outcome.Outcome = OutcomeFailure
		return outcome
	}
	switch {
	case result.StatusCode >= 200 && result.StatusCode < 300:
		outcome.Outcome = OutcomeSuccess
	case result.StatusCode == 429:
		outcome.Outcome = OutcomeFailure
		outcome.ErrorCode = ErrorRateLimited
	case result.StatusCode == 408 || result.StatusCode == 425 || result.StatusCode >= 500:
		outcome.Outcome = OutcomeFailure
		outcome.ErrorCode = ErrorRetryableStatus
	case result.StatusCode >= 300 && result.StatusCode < 400:
		outcome.Outcome = OutcomeFailure
		outcome.ErrorCode = ErrorRedirect
	default:
		outcome.Outcome = OutcomeFailure
		outcome.ErrorCode = ErrorPermanentStatus
	}
	return outcome
}
