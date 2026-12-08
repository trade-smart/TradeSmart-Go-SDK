package tradesmarttest

import (
	"context"
	"os"
	"runtime"
	"sync"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// streamStopWait bounds how long Close waits for the streams it built to stop (their closing handshake);
// a stream still running after it is cut when the server closes. With the stream's own grace for a handler
// still running, Close returns within 5 s.
const streamStopWait = 2 * time.Second

// Stream returns a real stream of the broker, not started: Start connects it with the synthetic token
// Token(). opts may be nil; opts.Config nil means Config(), and a configuration whose URLs are not the
// broker's is refused. Its live option chains (OptionChain) read the broker's script master. Close stops
// it, or the broker's Close does.
func (b *OfflineBroker) Stream(opts *tradesmart.StreamOptions) (*tradesmart.TradeSmartStream, error) {
	if b.isClosed() {
		return nil, invalid("the offline broker is closed; create a new one")
	}
	o := tradesmart.StreamOptions{}
	if opts != nil {
		o = *opts
	}
	if o.Config == nil {
		o.Config = b.Config()
	} else if err := b.checkURLs(o.Config); err != nil {
		return nil, err
	}
	s, err := tradesmart.NewStream(b.s.clientID, b.token, &o)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		_ = s.Close() // never started: returns at once
		return nil, invalid("the offline broker is closed; create a new one")
	}
	b.streams = append(b.streams, s)
	return s, nil
}

// Tick updates an instrument's quote (the fields SetQuote accepts) and pushes the changed fields as a
// touchline feed (tf) and a depth feed (df) to the streams subscribed to it. An unknown field or a value that
// must be a number and is not is an error (nothing changes).
func (b *OfflineBroker) Tick(exchange, token string, fields map[string]any) error {
	wire, err := quoteFields.check(fields)
	if err != nil {
		return err
	}
	b.s.tick(exchange, token, wire)
	return nil
}

// DropStream cuts every stream connection at once (no closing handshake); the clients reconnect and
// resubscribe.
func (b *OfflineBroker) DropStream() { b.ws.dropAll() }

// RefuseStreamLogin answers the next stream connect with s="Not_Ok" (an *tradesmart.AuthenticationError
// from Start).
func (b *OfflineBroker) RefuseStreamLogin() { b.ws.refuseLogin.Store(true) }

// SilenceStream stops answering heartbeats, so the streams find the silence after 2 x the heartbeat interval
// (about 1 s) and reconnect.
func (b *OfflineBroker) SilenceStream() { b.ws.silenced.Store(true) }

// ResumeStream answers heartbeats again.
func (b *OfflineBroker) ResumeStream() { b.ws.silenced.Store(false) }

// InstrumentsDir returns the broker's private script-master folder (ClientConfig.InstrumentsDir of its
// clients and streams); Close deletes it.
func (b *OfflineBroker) InstrumentsDir() string { return b.dir }

// Close stops the streams Stream built, then the server (cutting any other stream connection and ending a
// request a drill holds), then deletes the private script-master folder; it returns within 5 s (on Windows up
// to 2 s more: deleting the folder is retried there while an indexer or a virus scanner briefly holds a file
// in it, as the testing package's TempDir does). Clients built before stay usable as objects, but their
// calls fail; close them yourself, and close streams built some other way before the broker.
//
// A second Close, also one running at the same time as the first, waits until the first has finished. When
// deleting the folder failed, it returns that error and tries the deletion once more; otherwise nil.
//
//nolint:contextcheck // Close takes no context (io.Closer): its waits are bounded by streamStopWait
func (b *OfflineBroker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		<-b.done
		return b.removeFolderAgain()
	}
	b.closed = true
	streams := b.streams
	b.streams = nil
	b.mu.Unlock()
	defer close(b.done)

	ctx, cancel := context.WithTimeout(context.Background(), streamStopWait)
	var wg sync.WaitGroup
	for _, s := range streams {
		wg.Go(func() { _ = s.Stop(ctx) }) // a stream's own error (a refused login, ...) is not the broker's
	}
	wg.Wait()
	cancel()
	b.rest.stop() // a request held by DrillTimeoutAfterSend stops waiting
	b.ws.close()
	b.server.Close()
	b.folderMu.Lock()
	defer b.folderMu.Unlock()
	b.folderErr = b.removeDir(b.dir)
	return b.folderErr
}

// removeFolderAgain is a later Close: nil once the folder is gone, else one more attempt to delete it.
func (b *OfflineBroker) removeFolderAgain() error {
	b.folderMu.Lock()
	defer b.folderMu.Unlock()
	if b.folderErr != nil {
		b.folderErr = b.removeDir(b.dir)
	}
	return b.folderErr
}

// folderRemoveBudget bounds how long deleting the private folder is retried (on Windows only).
const folderRemoveBudget = 2 * time.Second

// removePrivateFolder deletes the broker's folder, retrying on Windows (folderRemovalRetries).
func removePrivateFolder(dir string) error {
	return removeFolder(dir, os.RemoveAll, folderRemovalRetries(runtime.GOOS), folderRemoveBudget)
}

// folderRemovalRetries reports whether a failed deletion is retried on the platform goos: on Windows a file
// just written can be held for a moment by an indexer or a virus scanner (a sharing violation), which never
// happens on Unix.
func folderRemovalRetries(goos string) bool { return goos == "windows" }

// removeFolder calls remove(dir); when retry is set it tries again after a growing pause (1 ms, doubling up
// to 100 ms) until it succeeds or the next pause would pass budget, and returns the last result.
func removeFolder(dir string, remove func(string) error, retry bool, budget time.Duration) error {
	start := time.Now()
	pause := time.Millisecond
	for {
		err := remove(dir)
		if err == nil || !retry || time.Since(start)+pause > budget {
			return err
		}
		time.Sleep(pause)
		pause = min(2*pause, 100*time.Millisecond)
	}
}
