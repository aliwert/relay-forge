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
)

const (
	StatePending      = "pending"
	StateRetryWait    = "retry_wait"
	StateLeased       = "leased"
	StateDelivered    = "delivered"
	StateDeadLettered = "dead_lettered"

	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
)

type Outcome struct {
	Outcome         string
	StatusCode      int
	ErrorCode       string
	ResponseExcerpt []byte
	Duration        time.Duration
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
	}
	if result.ErrorCode != "" {
		outcome.Outcome = OutcomeFailure
		return outcome
	}
	if result.StatusCode >= 200 && result.StatusCode < 300 {
		outcome.Outcome = OutcomeSuccess
		return outcome
	}
	if result.StatusCode >= 300 && result.StatusCode < 400 {
		outcome.ErrorCode = "redirect"
	} else {
		outcome.ErrorCode = "non_2xx"
	}
	outcome.Outcome = OutcomeFailure
	return outcome
}
