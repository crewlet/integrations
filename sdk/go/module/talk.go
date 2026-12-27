package module

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"unicode/utf8"
)

// The bounds the engine holds a run to. A program past one of them is ended, so what
// does not fit yet waits here for its turn.
const (
	// maxOpen is how many calls are open at once, an answer that has not been read to
	// its end included.
	maxOpen = 32

	// maxLine is the longest line, and what the lines of all calls without a result
	// come to together.
	maxLine = 4 << 20

	// maxWords is what the engine reads of a line for its log, and of the sentence
	// that says why there is no answer.
	maxWords = 2 << 10
)

// talk is the program's side of its conversation with the engine: what it has asked
// for, and who waits for what comes of it.
type talk struct {
	in *bufio.Reader

	mu      sync.Mutex
	out     io.Writer
	last    uint64           // the last call's number. None is used twice
	queue   []*call          // calls there is no room for yet, in turn
	sent    map[uint64]*call // calls whose result has not come
	open    int              // calls the engine counts against maxOpen
	held    int              // what the lines of sent calls come to
	unread  []*body          // answers with more to come, oldest first
	reading bool             // whether a goroutine reads results
	over    error            // why nothing can be asked for any more
}

// call is one thing asked of the engine.
type call struct {
	id uint64

	// line is nil once it is sent, and size what it came to.
	line []byte
	size int

	// request is whether it can be given up, which a read and a write can't: the
	// engine answers those at once.
	request bool

	// of is the answer whose next piece it asks for.
	of *body

	// left is whether nobody waits for its result any more.
	left bool

	// came has room for the one result there is, and is closed where none will come.
	came chan result
}

// result is what came of a call.
type result struct {
	Result  uint64            `json:"result"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Outcome Outcome           `json:"outcome"`
	Unkept  string            `json:"unkept"`
	Body    string            `json:"body"`
	Bytes   []byte            `json:"bytes"`
	More    bool              `json:"more"`
	Value   json.RawMessage   `json:"value"`
	Refused string            `json:"refused"`
	Failed  string            `json:"failed"`
	Unsure  bool              `json:"unsure"`

	// rest is what is left of an answer that says there is more.
	rest *body
}

// piece is the part of an answer's body that came with r.
func (r *result) piece() []byte {
	if r.Bytes != nil {
		return r.Bytes
	}
	return []byte(r.Body)
}

func (r *result) err() error {
	if r.Refused == "" && r.Failed == "" {
		return nil
	}
	return &CallError{Said: r.Refused + r.Failed, Refused: r.Refused != "", Unsure: r.Unsure}
}

// CallError is a request, or a use of the run's memory, that nothing came of.
type CallError struct {
	// Said is why, in the engine's words.
	Said string

	// Refused says that the engine did not do it, and that asking again changes
	// nothing: what is wrong is the request, or the definition.
	Refused bool

	// Unsure says that the request may have changed something at the vendor all the
	// same. Look there before you ask again.
	Unsure bool
}

func (e *CallError) Error() string { return e.Said }

func newTalk(in io.Reader, out io.Writer) *talk {
	return &talk{in: bufio.NewReaderSize(in, 64<<10), out: out, sent: map[uint64]*call{}}
}

// question reads the line a run begins with.
func (t *talk) question() (json.RawMessage, error) {
	line, err := t.in.ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("reading the question: %w", err)
	}
	var first struct {
		Protocol int             `json:"protocol"`
		Question json.RawMessage `json:"question"`
	}
	if err := json.Unmarshal(line, &first); err != nil {
		return nil, fmt.Errorf("reading the question: %w", err)
	}
	if first.Protocol != version {
		return nil, fmt.Errorf("the question is in protocol %d, and this program speaks %d", first.Protocol, version)
	}
	return first.Question, nil
}

// ask has the engine do one thing and waits for what comes of it. ctx ends the wait,
// and so does over, the end of the time there is for an answer.
func (t *talk) ask(ctx context.Context, over <-chan struct{}, does string, with any, request bool) (*result, error) {
	what, err := encode(with)
	if err != nil {
		return nil, err
	}
	c, err := t.begin(does, what, request)
	if err != nil {
		return nil, err
	}
	why := context.DeadlineExceeded
	select {
	case r, there := <-c.came:
		return t.outcome(r, there)
	case <-over:
	case <-ctx.Done():
		why = ctx.Err()
	}
	if t.leave(c) {
		return nil, why
	}
	r, there := <-c.came
	return t.outcome(r, there)
}

func (t *talk) outcome(r result, there bool) (*result, error) {
	if !there {
		t.mu.Lock()
		defer t.mu.Unlock()
		return nil, t.over
	}
	if err := r.err(); err != nil {
		return nil, err
	}
	return &r, nil
}

// begin puts a call in the queue, and sends it where there is room.
func (t *talk) begin(does string, what []byte, request bool) (*call, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over != nil {
		return nil, t.over
	}
	t.last++
	c := &call{id: t.last, request: request, came: make(chan result, 1)}
	c.line = fmt.Appendf(nil, `{"call":%d,%q:%s}`, c.id, does, what)
	if c.size = len(c.line); c.size > maxLine {
		return nil, fmt.Errorf("this comes to %d bytes, and the engine takes %d MiB at once", c.size, maxLine>>20)
	}
	t.queue = append(t.queue, c)
	t.next()
	return c, nil
}

// next sends the calls that there is room for. t.mu is held.
func (t *talk) next() {
	for len(t.queue) > 0 && t.open < maxOpen && t.held+t.queue[0].size <= maxLine {
		c := t.queue[0]
		t.queue = t.queue[1:]
		t.open++
		t.held += c.size
		t.send(c)
	}
	// Each place is taken by an answer that nobody reads on, and whoever has them may
	// be waiting for the very call that finds no room. So the oldest is read into this
	// program's memory, piece by piece until it is over.
	if len(t.queue) > 0 && len(t.sent) == 0 && len(t.unread) > 0 {
		t.unread[0].fetch()
	}
}

// send writes a call's line, and has its result read. t.mu is held.
func (t *talk) send(c *call) {
	t.sent[c.id] = c
	t.write(c.line)
	c.line = nil
	if !t.reading {
		t.reading = true
		go t.read()
	}
}

// write writes one line. t.mu is held.
func (t *talk) write(line []byte) {
	if t.over != nil {
		return
	}
	if _, err := t.out.Write(append(line, '\n')); err != nil {
		t.end(fmt.Errorf("writing to the engine: %w", err))
	}
}

// end lets nothing more be asked for, and wakes whoever waits. t.mu is held.
func (t *talk) end(why error) {
	sent, queue := t.sent, t.queue
	t.over, t.sent, t.queue = why, map[uint64]*call{}, nil
	for _, c := range sent {
		close(c.came)
		if c.of != nil {
			c.of.heard(&result{Failed: why.Error()})
		}
	}
	for _, c := range queue {
		close(c.came)
	}
}

// read takes in results for as long as any is to come. A program that waits for its
// input with nothing owed to it would wait for ever, and the engine ends that.
func (t *talk) read() {
	for on := true; on; {
		line, err := t.in.ReadBytes('\n')
		var r result
		if err == nil {
			err = json.Unmarshal(line, &r)
		}
		t.mu.Lock()
		if err != nil {
			if t.over == nil {
				t.end(fmt.Errorf("the engine has ended the run: %w", err))
			}
		} else {
			t.heard(r)
		}
		t.reading = t.over == nil && len(t.sent) > 0
		on = t.reading
		t.mu.Unlock()
	}
}

// heard takes in a result. t.mu is held.
func (t *talk) heard(r result) {
	c := t.sent[r.Result]
	if c == nil {
		return
	}
	delete(t.sent, c.id)
	switch {
	case c.of != nil:
		c.of.heard(&r)
	case r.More && !c.left:
		t.held -= c.size
		r.rest = &body{talk: t, id: c.id, text: r.piece(), more: true}
		t.unread = append(t.unread, r.rest)
	default:
		t.held -= c.size
		t.open--
	}
	c.came <- r
	t.next()
}

// leave gives a call up, and is false where its result is there or about to be.
func (t *talk) leave(c *call) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := slices.Index(t.queue, c); i >= 0 {
		t.queue = slices.Delete(t.queue, i, i+1)
		return true
	}
	if !c.request || t.sent[c.id] == nil {
		return false
	}
	c.left = true
	t.close(c.id)
	return true
}

// close tells the engine that no more of a request is wanted. t.mu is held.
func (t *talk) close(id uint64) { t.write(fmt.Appendf(nil, `{"close":%d}`, id)) }

// log writes a line for the node's log.
func (t *talk) log(level slog.Level, words string) {
	name := "debug"
	switch {
	case level >= slog.LevelError:
		name = "error"
	case level >= slog.LevelWarn:
		name = "warn"
	case level >= slog.LevelInfo:
		name = "info"
	}
	line, err := encode(struct {
		Log   string `json:"log"`
		Level string `json:"level"`
	}{cut(words), name})
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.write(line)
}

// errAnswered is what a goroutine is told that asks for something after its handler
// has returned.
var errAnswered = errors.New("the program has given its answer already")

// finish writes the line a run ends with: the answer, or why there is none.
func (t *talk) finish(answer []byte, why error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over != nil {
		return t.over
	}
	line := slices.Concat([]byte(`{"answer":`), answer, []byte("}"))
	if why == nil {
		why = t.unfit(line)
	}
	if why != nil {
		words, err := encode(cut(why.Error()))
		if err != nil {
			return err
		}
		line = slices.Concat([]byte(`{"failed":`), words, []byte("}"))
	}
	t.write(line)
	if t.over != nil {
		return t.over
	}
	t.end(errAnswered)
	return nil
}

// unfit is why an answer can't be given, nil where it can. t.mu is held.
func (t *talk) unfit(line []byte) error {
	waits := len(t.queue)
	for _, c := range t.sent {
		if c.of == nil && !c.left {
			waits++
		}
	}
	switch {
	case waits > 0:
		return fmt.Errorf("the handler returned while %d of its requests had no answer yet: "+
			"wait for each, or end its context, so that nothing is done that nobody looks at", waits)
	case len(line) > maxLine:
		return fmt.Errorf("the answer comes to %d bytes, and the engine takes %d MiB at once", len(line), maxLine>>20)
	}
	return nil
}

// body is an answer's body that did not fit one line. The engine has the rest, and is
// asked for the next piece once this one is read.
type body struct {
	talk *talk
	id   uint64 // the request's call

	// wait waits for a piece, and is why it does so no longer.
	wait func(came <-chan struct{}) error

	// All of this is under talk.mu.
	text   []byte        // what has come and was not read
	more   bool          // whether the engine has more
	came   chan struct{} // closed once the piece on its way is there, nil where none is
	failed error
	closed bool
}

func (b *body) Read(p []byte) (int, error) {
	b.talk.mu.Lock()
	defer b.talk.mu.Unlock()
	for {
		switch {
		case b.closed:
			return 0, http.ErrBodyReadAfterClose
		case len(b.text) > 0 || len(p) == 0:
			n := copy(p, b.text)
			b.text = b.text[n:]
			return n, nil
		case b.failed != nil:
			return 0, b.failed
		case !b.more:
			return 0, io.EOF
		}
		came := b.fetch()
		b.talk.mu.Unlock()
		err := b.wait(came)
		b.talk.mu.Lock()
		if err != nil && b.failed == nil {
			b.failed = err
			b.leave()
		}
	}
}

// Close lets the rest go.
func (b *body) Close() error {
	b.talk.mu.Lock()
	defer b.talk.mu.Unlock()
	b.closed, b.text = true, nil
	b.leave()
	return nil
}

// leave tells the engine that the rest is not wanted, where there is any. talk.mu is
// held.
func (b *body) leave() {
	if b.more {
		b.talk.close(b.id)
		b.done()
	}
}

// done gives the answer's place to another call. talk.mu is held.
func (b *body) done() {
	b.more = false
	b.talk.open--
	b.talk.unread = slices.DeleteFunc(b.talk.unread, func(o *body) bool { return o == b })
	b.talk.next()
}

// fetch asks for the next piece, unless that is on its way, and says when it is there.
// talk.mu is held.
func (b *body) fetch() <-chan struct{} {
	if b.came != nil {
		return b.came
	}
	came := make(chan struct{})
	b.came = came
	if b.talk.over != nil {
		b.heard(&result{Failed: b.talk.over.Error()})
		return came
	}
	b.talk.last++
	b.talk.send(&call{id: b.talk.last, of: b, line: fmt.Appendf(nil, `{"call":%d,"more":%d}`, b.talk.last, b.id),
		came: make(chan result, 1)})
	return came
}

// heard takes the next piece in. talk.mu is held.
func (b *body) heard(r *result) {
	close(b.came)
	b.came = nil
	if !b.more {
		return // it was given up meanwhile
	}
	if b.failed = r.err(); b.failed == nil {
		b.text = append(b.text, r.piece()...)
	}
	if !r.More {
		b.done()
	}
}

// encode is v as JSON in one line, with its text as it is: an agent reads some of it.
func encode(v any) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// cut is what the engine reads of words.
func cut(words string) string {
	if len(words) <= maxWords {
		return words
	}
	end := maxWords
	for !utf8.RuneStart(words[end]) {
		end--
	}
	return words[:end]
}
