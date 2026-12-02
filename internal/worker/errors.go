package worker

import "errors"

var (
	ErrInvalidConcurrency = errors.New("worker concurrency must be at least 1")
	ErrInvalidTiming      = errors.New("worker durations must be positive")
)
