package delivery

import (
	"testing"

	"github.com/aliwert/relay-forge/internal/outbound"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name      string
		result    outbound.Result
		wantState string
		wantCode  string
	}{
		{"success", outbound.Result{StatusCode: 204}, OutcomeSuccess, ""},
		{"server error", outbound.Result{StatusCode: 503}, OutcomeFailure, ErrorRetryableStatus},
		{"client error", outbound.Result{StatusCode: 404}, OutcomeFailure, ErrorPermanentStatus},
		{"rate limited", outbound.Result{StatusCode: 429}, OutcomeFailure, ErrorRateLimited},
		{"redirect", outbound.Result{StatusCode: 302}, OutcomeFailure, "redirect"},
		{"timeout", outbound.Result{ErrorCode: "timeout"}, OutcomeFailure, "timeout"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := Classify(test.result)
			if got.Outcome != test.wantState || got.ErrorCode != test.wantCode {
				t.Errorf("Classify = %+v, want %s/%s", got, test.wantState, test.wantCode)
			}
		})
	}
}

func TestValidTransition(t *testing.T) {
	allowed := [][2]string{
		{StatePending, StateLeased},
		{StateRetryWait, StateLeased},
		{StateLeased, StateDelivered},
		{StateLeased, StateDeadLettered},
		{StateLeased, StateRetryWait},
		{StateDeadLettered, StatePending},
	}
	for _, pair := range allowed {
		if !ValidTransition(pair[0], pair[1]) {
			t.Errorf("transition %s->%s rejected", pair[0], pair[1])
		}
	}
	denied := [][2]string{
		{StatePending, StateDelivered},
		{StateDelivered, StatePending},
		{StateLeased, StateLeased},
	}
	for _, pair := range denied {
		if ValidTransition(pair[0], pair[1]) {
			t.Errorf("transition %s->%s accepted", pair[0], pair[1])
		}
	}
}
