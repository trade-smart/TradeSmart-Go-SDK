package tradesmart

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// The prompts of the login command: one line of stdin each, ended by the cancellation of the command's
// context. A key is asked for without echo when stdin is a terminal (echoOff, per platform, with the
// standard library's syscall package only); otherwise the line is read after one warning that it may show.

// cancelGrace is how long a prompt whose input ended waits for a cancellation that may still be on its way
// (Ctrl-C on a Windows console) before it reports the end of the input.
const cancelGrace = 300 * time.Millisecond

// lineResult is one read of stdin.
type lineResult struct {
	line string
	err  error
}

// lineReader reads stdin line by line. A read runs on its own goroutine so that a cancellation ends the
// prompt at once; a read cut short this way is picked up by the next prompt (there is none after a
// cancellation: the command ends) and its goroutine ends when stdin yields a line or closes.
type lineReader struct {
	r       *bufio.Reader
	pending chan lineResult
}

func newLineReader(in io.Reader) *lineReader {
	if in == nil {
		return &lineReader{}
	}
	return &lineReader{r: bufio.NewReader(in)}
}

// read returns the next line without its line end; io.EOF at the end of the input (a last line without a
// line end is still returned), errCLICancelled when ctx ends first.
func (l *lineReader) read(ctx context.Context) (string, error) {
	if l.r == nil {
		return "", io.EOF
	}
	if l.pending == nil {
		pending := make(chan lineResult, 1)
		l.pending = pending
		go func() {
			line, err := l.r.ReadString('\n')
			pending <- lineResult{line: line, err: err}
		}()
	}
	select {
	case res := <-l.pending:
		l.pending = nil
		if res.err != nil && res.line == "" {
			// On a Windows console Ctrl-C ends the pending read with no input before the interrupt arrives
			// (from another thread): an interrupt that follows within cancelGrace is the cancellation.
			grace := time.NewTimer(cancelGrace)
			defer grace.Stop()
			select {
			case <-ctx.Done():
				return "", errCLICancelled
			case <-grace.C:
			}
			return "", io.EOF // the end of the input, or a stdin that cannot be read
		}
		return strings.TrimRight(res.line, "\r\n"), nil
	case <-ctx.Done():
		return "", errCLICancelled
	}
}

// prompt writes text (no line end) to stdout and reads the answer.
func (r *cliRun) prompt(text string) (string, error) {
	_, _ = io.WriteString(r.io.stdout, text)
	return r.lines.read(r.ctx)
}

// readSecretOnStdin asks for a key: without echo when stdin is a terminal (the echo is restored on every
// path, a cancellation included), else on the plain line after one warning.
func (r *cliRun) readSecretOnStdin(text string) (string, error) {
	if f, ok := r.io.stdin.(*os.File); ok {
		if restore, ok := echoOff(f); ok {
			defer restore()
			answer, err := r.prompt(text)
			_, _ = fmt.Fprintln(r.io.stdout) // the Enter typed was not echoed
			return answer, err
		}
	}
	if !r.echoWarned {
		r.echoWarned = true
		r.errln("Warning: the input is not a terminal whose echo can be turned off; what you type may be shown.")
	}
	return r.prompt(text)
}
