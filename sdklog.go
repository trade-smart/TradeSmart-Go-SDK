package tradesmart

import (
	"context"
	"log/slog"
	"time"
)

// The logger names of contract section 13; each record carries its name as the attribute logger=<name>.
const (
	logRoot        = "tradesmart"
	logTransport   = "tradesmart.transport"
	logOrders      = "tradesmart.orders"
	logStream      = "tradesmart.stream"
	logInstruments = "tradesmart.instruments"
)

// loggerNames returns the five logger names, root first.
func loggerNames() []string {
	return []string{logRoot, logTransport, logOrders, logStream, logInstruments}
}

// sdkLog is the logging of one client or stream: the user's *slog.Logger with the five named loggers. The
// zero value and a nil logger discard every record; the SDK never falls back to slog.Default.
type sdkLog struct {
	loggers map[string]*slog.Logger
}

// newSDKLog returns the logging over logger; nil discards every record. A handler whose WithAttrs panics
// discards that logger's records: the panic is dropped, and no record is written without its logger name.
func newSDKLog(logger *slog.Logger) sdkLog {
	if logger == nil {
		logger = discardLogger()
	}
	loggers := make(map[string]*slog.Logger, 5)
	for _, name := range loggerNames() {
		loggers[name] = namedLogger(logger, name)
	}
	return sdkLog{loggers: loggers}
}

// namedLogger returns logger with the attribute logger=name, or a discarding logger when the handler's
// WithAttrs panics.
func namedLogger(logger *slog.Logger, name string) (named *slog.Logger) {
	defer func() {
		if recover() != nil {
			named = discardLogger()
		}
	}()
	return logger.With(slog.String("logger", name))
}

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

// named returns the logger for one of the five names (any other name gives the root logger). Records
// written to it directly must hold only redacted text; prefer log, which takes only safeText.
func (l sdkLog) named(name string) *slog.Logger {
	if logger, ok := l.loggers[name]; ok {
		return logger
	}
	if logger, ok := l.loggers[logRoot]; ok {
		return logger
	}
	return discardLogger()
}

// enabled reports whether the named logger writes records at level, so a caller can skip building them.
// A handler whose Enabled panics counts as disabled: the panic is dropped.
func (l sdkLog) enabled(ctx context.Context, name string, level slog.Level) (on bool) {
	defer func() {
		if recover() != nil {
			on = false
		}
	}()
	return l.named(name).Enabled(ctx, level)
}

// log writes one record to the named logger. The message and every attribute are safe values (already
// redacted). A failing handler never disturbs the call that logged: its panic, in Enabled or in Handle, is
// dropped (a panic in Enabled drops the record).
func (l sdkLog) log(ctx context.Context, name string, level slog.Level, msg safeText, attrs ...safeAttr) {
	defer func() {
		// Dropped on purpose: a broken handler must not fail an order call that already has its outcome,
		// nor the stream goroutine that logged.
		_ = recover()
	}()
	logger := l.named(name)
	if !logger.Enabled(ctx, level) {
		return
	}
	list := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		list[i] = a.attr
	}
	logger.LogAttrs(ctx, level, msg.text, list...)
}

// safeText is text that went through redact; only safe makes one from a string.
type safeText struct{ text string }

// safe returns text redacted, ready for a log record.
func safe(text string) safeText { return safeText{text: redact(text)} }

// String returns the redacted text.
func (s safeText) String() string { return s.text }

// safeAttr is a log attribute whose value holds no secret: redacted text or a number.
type safeAttr struct{ attr slog.Attr }

// safeString is a text attribute.
func safeString(key string, value safeText) safeAttr { return safeAttr{slog.String(key, value.text)} }

// safeInt is an integer attribute.
func safeInt(key string, value int64) safeAttr { return safeAttr{slog.Int64(key, value)} }

// safeDuration is a duration attribute.
func safeDuration(key string, value time.Duration) safeAttr {
	return safeAttr{slog.Duration(key, value)}
}
