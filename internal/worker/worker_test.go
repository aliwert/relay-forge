package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/delivery"
)

type stubClaimer struct {
	claim func(ctx context.Context, owner string, leaseDuration time.Duration, limit int) ([]delivery.Claim, error)
}

func (s *stubClaimer) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) ([]delivery.Claim, error) {
	return s.claim(ctx, owner, leaseDuration, limit)
}

type stubRecoverer struct {
	calls atomic.Int64
}

func (s *stubRecoverer) RecoverExpired(context.Context, int) error {
	s.calls.Add(1)
	return nil
}

type stubProcessor struct {
	process func(ctx context.Context, claim delivery.Claim) error
}

func (s *stubProcessor) Process(ctx context.Context, claim delivery.Claim) error {
	return s.process(ctx, claim)
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	if _, err := New(nil, nil, nil, testLogger(), "owner", 0, time.Second, time.Millisecond, time.Second); !errors.Is(err, ErrInvalidConcurrency) {
		t.Errorf("error = %v, want ErrInvalidConcurrency", err)
	}
}

func TestWorkerBoundsInFlightClaims(t *testing.T) {
	var claimCount atomic.Int64
	claimer := &stubClaimer{claim: func(context.Context, string, time.Duration, int) ([]delivery.Claim, error) {
		return []delivery.Claim{{DeliveryID: "delivery-" + string(rune('a'+claimCount.Add(1)))}}, nil
	}}

	var mu sync.Mutex
	active := 0
	peak := 0
	started := make(chan struct{}, 64)
	release := make(chan struct{})
	processor := &stubProcessor{process: func(context.Context, delivery.Claim) error {
		mu.Lock()
		active++
		if active > peak {
			peak = active
		}
		mu.Unlock()
		started <- struct{}{}
		<-release
		mu.Lock()
		active--
		mu.Unlock()
		return nil
	}}

	recoverer := &stubRecoverer{}
	w, err := New(claimer, recoverer, processor, testLogger(), "owner", 3, time.Second, 5*time.Millisecond, time.Second)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not start three in-flight deliveries")
		}
	}
	mu.Lock()
	current := active
	mu.Unlock()
	if current != 3 || peak != 3 {
		t.Errorf("active = %d, peak = %d; want 3/3", current, peak)
	}

	close(release)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not shut down")
	}
	if recoverer.calls.Load() == 0 {
		t.Error("worker never attempted expired-lease recovery")
	}
}

func TestWorkerCancelsInFlightAfterGrace(t *testing.T) {
	claimer := &stubClaimer{claim: func(context.Context, string, time.Duration, int) ([]delivery.Claim, error) {
		return []delivery.Claim{{DeliveryID: "delivery-1"}}, nil
	}}
	canceled := make(chan struct{}, 1)
	started := make(chan struct{}, 1)
	processor := &stubProcessor{process: func(ctx context.Context, _ delivery.Claim) error {
		started <- struct{}{}
		<-ctx.Done()
		canceled <- struct{}{}
		return ctx.Err()
	}}

	w, err := New(claimer, nil, processor, testLogger(), "owner", 1, time.Second, 5*time.Millisecond, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start in-flight delivery")
	}
	select {
	case <-canceled:
		t.Fatal("work context cancelled before root shutdown")
	default:
	}
	cancel()

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight work was not cancelled after grace")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not shut down")
	}
}

func TestWorkerShutdownIsHardBounded(t *testing.T) {
	claimer := &stubClaimer{claim: func(context.Context, string, time.Duration, int) ([]delivery.Claim, error) {
		return []delivery.Claim{{DeliveryID: "delivery-stuck"}}, nil
	}}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	processor := &stubProcessor{process: func(context.Context, delivery.Claim) error {
		started <- struct{}{}
		<-release
		return nil
	}}

	w, err := New(claimer, nil, processor, testLogger(), "owner", 1, time.Second, 5*time.Millisecond, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("processor never started")
	}
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run exceeded the hard shutdown bound")
	}
	close(release)
}
