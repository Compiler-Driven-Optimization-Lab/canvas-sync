package canvas

import (
	"context"
	"sync"
)

// Concurrency is how many requests Parallel runs at once: enough to hide
// Canvas's latency, few enough to stay clear of its rate limit (which the
// client retries anyway).
const Concurrency = 8

// Parallel calls fn for each index below n, Concurrency at a time, and
// returns the first error. After an error, calls not yet started are
// skipped, and ctx passed to running ones is canceled.
func Parallel(ctx context.Context, n int, fn func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		first   error
		started = make(chan struct{}, Concurrency)
	)
	for i := 0; i < n; i++ {
		started <- struct{}{}
		if ctx.Err() != nil {
			<-started
			break
		}
		wg.Add(1)
		go func(i int) {
			defer func() { <-started; wg.Done() }()
			if err := fn(ctx, i); err != nil {
				mu.Lock()
				if first == nil {
					first = err
					cancel()
				}
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	return first
}
