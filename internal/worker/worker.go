package worker

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aliwert/relay-forge/internal/delivery"
)

type Claimer interface {
	Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) ([]delivery.Claim, error)
}

type Recoverer interface {
	RecoverExpired(ctx context.Context, limit int) error
}

type Processor interface {
	Process(ctx context.Context, claim delivery.Claim) error
}

type Metrics interface {
	ObserveClaim(result string)
	ObserveRecovery(result string)
	ObservePoll(result string)
	SetInFlight(count int)
}

type Worker struct {
	claimer       Claimer
	recoverer     Recoverer
	processor     Processor
	logger        *slog.Logger
	owner         string
	concurrency   int
	leaseDuration time.Duration
	pollInterval  time.Duration
	shutdownGrace time.Duration
	metrics       Metrics
	inFlight      atomic.Int64
}

func New(claimer Claimer, recoverer Recoverer, processor Processor, logger *slog.Logger, owner string, concurrency int, leaseDuration, pollInterval, shutdownGrace time.Duration, metrics ...Metrics) (*Worker, error) {
	if concurrency < 1 {
		return nil, ErrInvalidConcurrency
	}
	if leaseDuration <= 0 || pollInterval <= 0 || shutdownGrace <= 0 {
		return nil, ErrInvalidTiming
	}
	w := &Worker{
		claimer:       claimer,
		recoverer:     recoverer,
		processor:     processor,
		logger:        logger,
		owner:         owner,
		concurrency:   concurrency,
		leaseDuration: leaseDuration,
		pollInterval:  pollInterval,
		shutdownGrace: shutdownGrace,
	}
	if len(metrics) > 0 {
		w.metrics = metrics[0]
	}
	return w, nil
}

func (w *Worker) Run(ctx context.Context) error {
	workCtx, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()

	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			timer := time.NewTimer(w.shutdownGrace)
			defer timer.Stop()
			select {
			case <-timer.C:
				cancelWork()
			case <-watchDone:
			}
		case <-watchDone:
		}
	}()
	defer close(watchDone)

	slots := make(chan struct{}, w.concurrency)
	var wg sync.WaitGroup
	defer func() {
		cancelWork()
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(w.shutdownGrace):
		}
	}()

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		if w.recoverer != nil {
			if err := w.recoverer.RecoverExpired(ctx, w.concurrency); err != nil {
				w.logger.Warn("lease recovery failed", "error", err)
				w.observeRecovery("error")
			} else {
				w.observeRecovery("ok")
			}
		}

		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
			claims, err := w.claimer.Claim(ctx, w.owner, w.leaseDuration, 1)
			if err != nil {
				<-slots
				w.logger.Warn("claim failed", "error", err)
				w.observeClaim("error")
				w.observePoll("error")
				if !w.wait(ctx, ticker.C) {
					return nil
				}
				continue
			}
			if len(claims) == 0 {
				<-slots
				w.observeClaim("empty")
				w.observePoll("empty")
				if !w.wait(ctx, ticker.C) {
					return nil
				}
				continue
			}

			w.observeClaim("claimed")
			w.observePoll("claimed")
			claim := claims[0]
			wg.Add(1)
			w.inFlight.Add(1)
			w.setInFlight()
			go func() {
				defer wg.Done()
				defer func() {
					<-slots
					w.inFlight.Add(-1)
					w.setInFlight()
				}()
				w.logger.Info("delivery started", "delivery_id", claim.DeliveryID, "event_id", claim.EventID, "attempt", claim.AttemptNumber)
				if err := w.processor.Process(workCtx, claim); err != nil {
					if workCtx.Err() == nil {
						w.logger.Warn("delivery failed", "delivery_id", claim.DeliveryID, "error", err)
					}
					return
				}
				w.logger.Info("delivery finished", "delivery_id", claim.DeliveryID)
			}()
		}
	}
}

func (w *Worker) observeClaim(result string) {
	if w.metrics != nil {
		w.metrics.ObserveClaim(result)
	}
}

func (w *Worker) observeRecovery(result string) {
	if w.metrics != nil {
		w.metrics.ObserveRecovery(result)
	}
}

func (w *Worker) observePoll(result string) {
	if w.metrics != nil {
		w.metrics.ObservePoll(result)
	}
}

func (w *Worker) setInFlight() {
	if w.metrics != nil {
		w.metrics.SetInFlight(int(w.inFlight.Load()))
	}
}

func (w *Worker) wait(ctx context.Context, ticks <-chan time.Time) bool {
	select {
	case <-ctx.Done():
		return false
	case <-ticks:
		return true
	}
}
