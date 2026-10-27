package canvas

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestParallel(t *testing.T) {
	var running, most, done atomic.Int32
	err := Parallel(context.Background(), 40, func(ctx context.Context, i int) error {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(time.Millisecond)
		running.Add(-1)
		done.Add(1)
		return nil
	})
	if err != nil || done.Load() != 40 || most.Load() > Concurrency || most.Load() < 2 {
		t.Errorf("err %v, done %d, at most %d at once", err, done.Load(), most.Load())
	}

	boom := errors.New("boom")
	var calls atomic.Int32
	err = Parallel(context.Background(), 1000, func(ctx context.Context, i int) error {
		calls.Add(1)
		if i == 3 {
			return boom
		}
		time.Sleep(time.Millisecond)
		return nil
	})
	if !errors.Is(err, boom) || calls.Load() == 1000 {
		t.Errorf("err %v after %d calls", err, calls.Load())
	}
}
