package module

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
)

// Run is what a handler has while it answers one question: the vendor, through the
// engine, a small memory, and the node's log. It is safe for concurrent use.
//
// A HANDLER RETURNS ONCE ALL IT ASKED FOR IS ANSWERED. A goroutine it leaves behind with
// a request on its way makes the run a failure, since nobody would look at what came of
// that.
type Run struct {
	talk *talk

	// over is closed when the time there is for an answer is up.
	over <-chan struct{}

	// agent is whose own credential signs a request, empty for the question's.
	agent string
}

// For is the same run, with its requests signed as the agent with this handle where the
// auth takes an agent's own credential. A question about one agent needs no such thing.
func (r *Run) For(handle string) *Run {
	of := *r
	of.agent = handle
	return &of
}

// Recall reads what an earlier run remembered under key into value, a pointer, and is
// whether there is anything.
//
// The memory saves asking the vendor twice, and NOTHING MAY REST ON IT. It is in one
// node's memory, and gone when that restarts or when what the company gave changes. What
// is learnt with one agent's credential goes under a key that names the credential.
func (r *Run) Recall(ctx context.Context, key string, value any) (bool, error) {
	got, err := r.talk.ask(ctx, r.over, "read", key, false)
	if err != nil || len(got.Value) == 0 || string(got.Value) == "null" {
		return false, err
	}
	return true, json.Unmarshal(got.Value, value)
}

// Remember keeps value under key for the runs after this one, on this node. A nil value
// clears the key. A connection has 256 keys, 64 KiB for each value and 1 MiB for all of
// them.
func (r *Run) Remember(ctx context.Context, key string, value any) error {
	_, err := r.talk.ask(ctx, r.over, "write", struct {
		Key   string `json:"key"`
		Value any    `json:"value"`
	}{key, value}, false)
	return err
}

// Log writes to the node's log, where a run's lines are at debug, 200 of them at the
// most and 2 KiB of each. [Serve] makes it the default of log/slog and of log.
func (r *Run) Log() *slog.Logger {
	return slog.New(&logs{talk: r.talk, of: func(h slog.Handler) slog.Handler { return h }})
}

// wait waits for came, and is why it does so no longer.
func (r *Run) wait(ctx context.Context, came <-chan struct{}) error {
	select {
	case <-came:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.over:
		return context.DeadlineExceeded
	}
}

// logs writes each record as a line of the protocol.
type logs struct {
	talk *talk

	// of puts the attributes and groups so far on a handler.
	of func(slog.Handler) slog.Handler
}

func (l *logs) Enabled(context.Context, slog.Level) bool { return true }

func (l *logs) Handle(ctx context.Context, r slog.Record) error {
	var said bytes.Buffer
	level, message := r.Level, r.Message
	r.Message = ""
	if err := l.of(attributes(&said)).Handle(ctx, r); err != nil {
		return err
	}
	l.talk.log(level, strings.TrimSpace(message+" "+said.String()))
	return nil
}

// attributes writes a record's attributes alone: the engine's own log has the time and
// the level.
func attributes(to io.Writer) slog.Handler {
	return slog.NewTextHandler(to, &slog.HandlerOptions{Level: slog.Level(-1 << 10), ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && (a.Key == slog.TimeKey || a.Key == slog.LevelKey || a.Key == slog.MessageKey) {
			return slog.Attr{}
		}
		return a
	}})
}

func (l *logs) WithAttrs(more []slog.Attr) slog.Handler {
	return &logs{l.talk, func(h slog.Handler) slog.Handler { return l.of(h).WithAttrs(more) }}
}

func (l *logs) WithGroup(name string) slog.Handler {
	return &logs{l.talk, func(h slog.Handler) slog.Handler { return l.of(h).WithGroup(name) }}
}
