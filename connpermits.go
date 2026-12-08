package tradesmart

import (
	"context"
	"sync"
	"time"
)

// connPermits caps the requests of one client in flight at once at max_connections. net/http's
// MaxConnsPerHost makes a request wait for a connection with no timeout of its own; the permits sit in front
// of it and turn that wait into the pool wait of contract section 3.3, which ends with the pool-timeout
// kind and provably sent nothing. A permit is held from before the request is handed to net/http until its
// whole response was read. Safe for concurrent use; it starts no goroutine.
type connPermits struct {
	// slots holds one value per permit taken.
	slots chan struct{}
	// onWait, when set (tests only, before the goroutine that waits starts), is called when a caller starts
	// waiting for a permit.
	onWait func()
}

// newConnPermits returns limit permits (at least one).
func newConnPermits(limit int) *connPermits {
	return &connPermits{slots: make(chan struct{}, max(limit, 1))}
}

// acquire waits up to wait for a permit. It returns the function that gives the permit back (calling it
// more than once gives back one permit), a *sendError of kind failurePoolTimeout when no permit came in
// time, or ctx's error when ctx is done first. A done ctx never gets a permit, also when one is free, so a
// cancelled call sends nothing.
func (p *connPermits) acquire(ctx context.Context, wait time.Duration) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case p.slots <- struct{}{}:
		return p.releaser(), nil
	default:
	}
	if wait <= 0 {
		return nil, &sendError{kind: failurePoolTimeout}
	}
	if p.onWait != nil {
		p.onWait()
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case p.slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-p.slots // the cancellation and the permit came together: give it back, send nothing
			return nil, err
		}
		return p.releaser(), nil
	case <-timer.C:
		return nil, &sendError{kind: failurePoolTimeout}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// releaser gives one permit back, once.
func (p *connPermits) releaser() func() {
	var once sync.Once
	return func() { once.Do(func() { <-p.slots }) }
}
