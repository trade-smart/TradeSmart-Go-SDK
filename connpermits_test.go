package tradesmart

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestConnPermitsTakeAndGiveBack(t *testing.T) {
	p := newConnPermits(2)
	ctx := context.Background()
	r1, err := p.acquire(ctx, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := p.acquire(ctx, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.acquire(ctx, 0); !isPoolTimeout(err) {
		t.Fatalf("third permit with no wait: %v, want the pool timeout", err)
	}
	r1()
	r1() // giving a permit back twice gives back one
	r3, err := p.acquire(ctx, 0)
	if err != nil {
		t.Fatalf("after one release: %v", err)
	}
	if _, err := p.acquire(ctx, 0); !isPoolTimeout(err) {
		t.Fatalf("a double release freed two permits: %v", err)
	}
	r2()
	r3()
}

func TestConnPermitsTimeoutAfterTheWait(t *testing.T) {
	p := newConnPermits(1)
	release, err := p.acquire(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	const wait = 150 * time.Millisecond
	start := time.Now()
	_, err = p.acquire(context.Background(), wait)
	elapsed := time.Since(start)
	if !isPoolTimeout(err) {
		t.Fatalf("%v, want the pool timeout", err)
	}
	if elapsed < wait || elapsed > wait+2*time.Second {
		t.Fatalf("failed after %v, want about %v", elapsed, wait)
	}
}

func TestConnPermitsWaiterGetsAFreedPermit(t *testing.T) {
	// In a bubble, synctest.Wait returns only once the waiter is durably blocked in acquire's wait, so the
	// release below always reaches a waiting caller, never the fast path.
	synctest.Test(t, func(t *testing.T) {
		p := newConnPermits(1)
		release, err := p.acquire(context.Background(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan error, 1)
		go func() {
			r, err := p.acquire(context.Background(), 10*time.Second)
			if err == nil {
				r()
			}
			got <- err
		}()
		synctest.Wait()
		select {
		case err := <-got:
			t.Fatalf("the waiter returned before the release: %v", err)
		default:
		}
		release()
		if err := <-got; err != nil {
			t.Fatalf("the waiter got %v", err)
		}
	})
}

func TestConnPermitsCallerCancel(t *testing.T) {
	p := newConnPermits(1)
	release, err := p.acquire(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	_, err = p.acquire(ctx, 10*time.Second)
	if !errors.Is(err, context.Canceled) || isPoolTimeout(err) {
		t.Fatalf("%v, want the cancellation", err)
	}
}

// A done context gets no permit even when one is free, so a cancelled call sends nothing.
func TestConnPermitsDoneContextTakesNothing(t *testing.T) {
	p := newConnPermits(1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.acquire(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v, want the cancellation", err)
	}
	r, err := p.acquire(context.Background(), 0)
	if err != nil {
		t.Fatalf("the permit was taken by the cancelled call: %v", err)
	}
	r()
}

func TestConnPermitsAtLeastOne(t *testing.T) {
	p := newConnPermits(0)
	r, err := p.acquire(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	r()
}

// isPoolTimeout reports whether err is the permits' pool-timeout failure.
func isPoolTimeout(err error) bool {
	var failure *sendError
	return errors.As(err, &failure) && failure.kind == failurePoolTimeout && !failure.sent
}
