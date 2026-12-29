package moduletest

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"
)

// protocol is the one this kit plays.
const protocol = 1

// The bounds the engine holds a run to.
const (
	maxOpen  = 32       // calls at once, those for more of an answer aside
	maxLine  = 4 << 20  // one line, and the lines of all calls without a result
	maxHeld  = 32 << 20 // the answers that the program has not read to their end
	maxPiece = 64 << 10 // what one line has of an answer's body
	maxLogs  = 200      // lines for the node's log
	maxWords = 2 << 10  // one of them, and why there is no answer
)

// talk is the engine's side of one run. A program reads from it what stands on its
// standard input, and writes to it what it writes to its standard output.
type talk struct {
	ctx   context.Context
	run   *run
	doing sync.WaitGroup // the calls that have no result yet

	mu      sync.Mutex
	news    sync.Cond // for a read that waits
	lines   []line    // what the program reads next
	part    []byte    // a line of the program's whose end has not come
	calls   map[uint64]*call
	open    int // those that count against maxOpen
	waiting int // what the lines of those without a result come to
	held    int // what the answers come to that are not over
	logs    int

	// over is closed when the run is, with an answer or the reason there is none.
	over   chan struct{}
	answer jsontext.Value
	err    error
}

// line is one for the program, and what follows once it has read it whole.
type line struct {
	text []byte
	read func()
}

// call is one that is not over.
type call struct {
	does string
	size int
	end  context.CancelFunc

	told   bool // whether the program has read its result
	closed bool

	// rest is what the program has not been given of an answer, and asked whether a
	// piece of it is on its way.
	rest  []byte
	asked bool
	whole int // what all of it comes to
}

// result is what the engine says came of a call.
type result struct {
	Result  uint64            `json:"result"`
	Status  int               `json:"status,omitzero"`
	Headers map[string]string `json:"headers,omitempty"`
	Outcome module.Outcome    `json:"outcome,omitempty"`
	Unkept  string            `json:"unkept,omitempty"`
	Body    string            `json:"body,omitempty"`
	Bytes   []byte            `json:"bytes,omitempty"`
	More    bool              `json:"more,omitzero"`
	Value   jsontext.Value    `json:"value,omitzero"`
	Refused string            `json:"refused,omitempty"`
	Failed  string            `json:"failed,omitempty"`
	Unsure  bool              `json:"unsure,omitzero"`

	body []byte // the whole of it
}

func newTalk(ctx context.Context, r *run, question jsontext.Value) *talk {
	t := &talk{ctx: ctx, run: r, calls: map[uint64]*call{}, over: make(chan struct{})}
	t.news.L = &t.mu
	t.lines = []line{{text: fmt.Appendf(nil, `{"protocol":%d,"question":%s}`+"\n", protocol, question)}}
	return t
}

// Read is the program reading its input. It has one line at the most, so what it has
// read of a run is its own doing, and not the vendor's speed.
func (t *talk) Read(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for len(t.lines) == 0 && !t.ended() {
		t.news.Wait()
	}
	if t.ended() {
		return 0, io.EOF
	}
	next := &t.lines[0]
	n := copy(p, next.text)
	if next.text = next.text[n:]; len(next.text) == 0 {
		if next.read != nil {
			next.read()
		}
		t.lines = t.lines[1:]
	}
	return n, nil
}

// Write is the program writing its output.
func (t *talk) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for rest := p; len(rest) > 0; {
		if t.ended() {
			return 0, io.ErrClosedPipe
		}
		text, after, whole := bytes.Cut(rest, []byte("\n"))
		if t.part = append(t.part, text...); len(t.part) > maxLine {
			t.breaks("it wrote a line of more than %d MiB", maxLine>>20)
			continue
		}
		if rest = after; whole {
			text, t.part = t.part, nil
			t.hears(text)
		}
	}
	return len(p), nil
}

// ended is whether the run is over. t.mu is held, as it is in all that follows.
func (t *talk) ended() bool {
	select {
	case <-t.over:
		return true
	default:
		return false
	}
}

// ends is the end of the run.
func (t *talk) ends(answer jsontext.Value, err error) {
	if t.ended() {
		return
	}
	t.answer, t.err = answer, err
	close(t.over)
	t.news.Broadcast()
}

// breaks is the end the engine gives a run whose program does not keep to the protocol.
func (t *talk) breaks(format string, args ...any) {
	t.ends(nil, fmt.Errorf("the program broke the protocol: "+format, args...))
}

// hears does what one line of the program's says.
func (t *talk) hears(text []byte) {
	var said map[string]jsontext.Value
	if !t.reads(text, &said) {
		return
	}
	number, level := said["call"], said["level"]
	delete(said, "call")
	delete(said, "level")
	if len(said) != 1 {
		t.breaks("%.120q says %d things, and a line says one", text, len(said))
		return
	}
	does := slices.Collect(maps.Keys(said))[0]
	with, asks := said[does], slices.Contains([]string{"send", "more", "read", "write"}, does)
	var id uint64
	switch {
	case asks != (number != nil):
		t.breaks("%.120q: a send, a more, a read and a write have a number, and nothing else has", text)
		return
	case level != nil && does != "log":
		t.breaks("%.120q: only a log line has a level", text)
		return
	case asks && !t.reads(number, &id):
		return
	}
	switch does {
	case "send":
		var q request
		if t.reads(with, &q) {
			t.asks(id, does, len(text), func(ctx context.Context, c *call) result {
				return t.run.send(ctx, q, func(bytes int) bool { return t.holds(c, bytes) })
			})
		}
	case "read":
		var key string
		if t.reads(with, &key) {
			t.asks(id, does, len(text), func(context.Context, *call) result { return t.run.read(key) })
		}
	case "write":
		var w struct {
			Key   string         `json:"key"`
			Value jsontext.Value `json:"value"`
		}
		if t.reads(with, &w) {
			t.asks(id, does, len(text), func(context.Context, *call) result { return t.run.write(w.Key, w.Value) })
		}
	case "more":
		var of uint64
		if t.reads(with, &of) {
			t.more(id, of)
		}
	case "close":
		if t.reads(with, &id) {
			t.close(id)
		}
	case "log":
		var words string
		if t.reads(with, &words) {
			t.log(words, level)
		}
	case "failed":
		var why string
		if t.reads(with, &why) {
			t.ends(nil, fmt.Errorf("the program failed: %s", cut(why)))
		}
	case "answer":
		if n := t.unread(); n > 0 {
			t.breaks("it answered with the results of %d of its calls unread", n)
			return
		}
		t.ends(with, nil)
	default:
		t.breaks("it says %q, which is nothing the engine knows", does)
	}
}

// reads takes a part of a line apart. One in another shape breaks the protocol.
func (t *talk) reads(text []byte, into any) bool {
	err := jsonv2.Unmarshal(text, into, jsonv2.RejectUnknownMembers(true))
	if _, is := errors.AsType[*jsontext.SyntacticError](err); is {
		t.breaks("%.120q: %w. Standard output is the conversation with the engine and has nothing else: what is for people is a log line, or goes to standard error", text, err)
	} else if err != nil {
		t.breaks("%.120q: %w", text, plain(err))
	}
	return err == nil
}

// unread is how many calls have a result that the program has not read, those it gave
// up aside. One for more says nothing of what was done, so it is none either.
func (t *talk) unread() (n int) {
	for _, c := range t.calls {
		if !c.told && !c.closed && c.does != "more" {
			n++
		}
	}
	return n
}

// opens is a new call.
func (t *talk) opens(id uint64, c *call) bool {
	switch {
	case t.calls[id] != nil:
		t.breaks("it used the number %d again before that call was over", id)
	case t.open == maxOpen && c.does != "more":
		t.breaks("it has more than %d calls open at once", maxOpen)
	case t.waiting+c.size > maxLine:
		t.breaks("its calls without a result come to more than %d MiB", maxLine>>20)
	default:
		if t.calls[id] = c; c.does != "more" {
			t.open++
		}
		t.waiting += c.size
		return true
	}
	return false
}

// asks has a request, a read or a write done.
func (t *talk) asks(id uint64, does string, size int, do func(context.Context, *call) result) {
	c := &call{does: does, size: size}
	if !t.opens(id, c) {
		return
	}
	var ctx context.Context
	ctx, c.end = context.WithCancel(t.ctx)
	t.doing.Go(func() {
		r := do(ctx, c)
		t.mu.Lock()
		defer t.mu.Unlock()
		t.waiting -= c.size
		c.rest = r.body
		t.says(id, c.piece(r), func() {
			if c.told = true; c.closed || len(c.rest) == 0 {
				t.lets(id)
			}
		})
	})
}

// holds is whether there is room for an answer of this many bytes, which it takes until
// the program has read it to its end or given it up.
func (t *talk) holds(c *call, bytes int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.held+bytes > maxHeld {
		return false
	}
	c.whole = bytes
	t.held += bytes
	return true
}

// says puts a result where the program reads it.
func (t *talk) says(id uint64, r result, read func()) {
	r.Result = id
	text, err := jsonv2.Marshal(r)
	if err != nil {
		panic(err) // every text in it is made valid, and nothing else can fail
	}
	t.lines = append(t.lines, line{append(text, '\n'), read})
	t.news.Broadcast()
}

// lets a call go: its number is free, and so is its place.
func (t *talk) lets(id uint64) {
	c := t.calls[id]
	if delete(t.calls, id); c.does != "more" {
		c.end()
		t.open--
		t.held -= c.whole
	}
}

// more gives the next piece of an answer.
func (t *talk) more(id, of uint64) {
	c := t.calls[of]
	if c == nil || !c.told || c.asked {
		t.breaks("it asked for more of call %d, which has no more to give now", of)
		return
	}
	if !t.opens(id, &call{does: "more"}) {
		return
	}
	c.asked = true
	r := c.piece(result{})
	if !r.More {
		t.lets(of)
	}
	t.says(id, r, func() {
		c.asked = false
		t.lets(id)
	})
}

// piece is r with the next piece of the answer's body in it. No character is cut in two.
func (c *call) piece(r result) result {
	end := len(c.rest)
	if end > maxPiece {
		r.More, end = true, maxPiece
		for back := range utf8.UTFMax - 1 {
			if at := maxPiece - 1 - back; utf8.RuneStart(c.rest[at]) {
				if !utf8.FullRune(c.rest[at:maxPiece]) {
					end = at
				}
				break
			}
		}
	}
	if piece := c.rest[:end]; utf8.Valid(piece) {
		r.Body = string(piece)
	} else {
		r.Bytes = piece
	}
	c.rest = c.rest[end:]
	return r
}

// close gives a request up. One that is over is no mistake: its end can cross with this.
func (t *talk) close(id uint64) {
	c := t.calls[id]
	switch {
	case c == nil:
		return
	case c.does != "send", c.closed:
		t.breaks("it closed call %d, which is no open request", id)
		return
	}
	c.closed = true
	c.end()
	if c.told {
		t.lets(id)
	}
}

// log is a line for the node's log.
func (t *talk) log(words string, level jsontext.Value) {
	at := "info"
	if level != nil {
		if err := jsonv2.Unmarshal(level, &at); err != nil || !slices.Contains([]string{"debug", "info", "warn", "error"}, strings.ToLower(at)) {
			t.breaks("%s is no level: a line is debug, info, warn or error", level)
			return
		}
	}
	switch t.logs++; {
	case t.logs <= maxLogs:
		t.run.t.Logf("the program logs (%s): %s", at, cut(words))
	case t.logs == maxLogs+1:
		t.run.t.Logf("the program logs more than %d lines, and the engine leaves out the rest", maxLogs)
	}
}

// plain is what is wrong with a JSON text, without this kit's own types in it.
func plain(err error) error {
	wrong, is := errors.AsType[*jsonv2.SemanticError](err)
	if !is {
		return err
	}
	at := strings.ReplaceAll(strings.TrimPrefix(string(wrong.JSONPointer), "/"), "/", ".")
	switch {
	case errors.Is(err, jsonv2.ErrUnknownName):
		return fmt.Errorf("the engine knows no key %s here", at)
	case wrong.Err != nil && at != "":
		return fmt.Errorf("%s: %w", at, wrong.Err)
	case wrong.Err != nil:
		return wrong.Err
	case at == "":
		return fmt.Errorf("it can't be %s", valued[wrong.JSONKind])
	}
	return fmt.Errorf("%s can't be %s", at, valued[wrong.JSONKind])
}

// valued is what a JSON value can be, for a sentence.
var valued = map[jsontext.Kind]string{'n': "null", 'f': "false", 't': "true", '"': "a text", '0': "a number", '{': "an object", '[': "a list"}

// cut is what the engine reads of words.
func cut(words string) string {
	if len(words) > maxWords {
		words = strings.ToValidUTF8(words[:maxWords], "")
	}
	return words
}
