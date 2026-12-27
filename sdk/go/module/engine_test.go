package module_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/crewlet/integrations/sdk/go/module"
)

// engine is the other end of a program's two pipes. A test reads what the program
// writes, and writes what it reads, a line at a time.
type engine struct {
	t     testing.TB
	in    *io.PipeWriter
	out   *bufio.Reader
	ended chan error

	reads, writes atomic.Bool // whether the program is at one of the pipes
}

// rests is what the program waits for once nothing else goes on in it: to read a line, or
// for a line it writes to be read.
func (e *engine) rests() (reads, writes bool) {
	synctest.Wait()
	return e.reads.Load(), e.writes.Load()
}

// at says that the program is at a pipe.
type at func(p []byte) (int, error)

func (a at) Read(p []byte) (int, error)  { return a(p) }
func (a at) Write(p []byte) (int, error) { return a(p) }

func during(is *atomic.Bool, does at) at {
	return func(p []byte) (int, error) {
		is.Store(true)
		defer is.Store(false)
		return does(p)
	}
}

// asks starts p with a question.
func asks(t testing.TB, p module.Program, question string) *engine {
	t.Helper()
	inOut, in := io.Pipe()
	out, outIn := io.Pipe()
	e := &engine{t: t, in: in, out: bufio.NewReader(out), ended: make(chan error, 1)}
	go func() {
		err := p.Answer(context.Background(), during(&e.reads, inOut.Read), during(&e.writes, outIn.Write))
		_ = outIn.Close()
		e.ended <- err
	}()
	t.Cleanup(func() { _ = in.Close(); _ = out.Close() })
	e.says(`{"protocol":1,"question":` + question + `}`)
	return e
}

// tool is a program with one tool, called t.
func tool(does module.Tool) module.Program {
	return module.Program{Tools: map[string]module.Tool{"t": does}}
}

const asked = `{"do":"tool","tool":"t"}`

// says has the program read these lines.
func (e *engine) says(lines ...string) {
	e.t.Helper()
	for _, line := range lines {
		if _, err := io.WriteString(e.in, line+"\n"); err != nil {
			e.t.Fatalf("saying %.80s: %v", line, err)
		}
	}
}

// line is what the program writes next, and empty once it has ended.
func (e *engine) line() string {
	e.t.Helper()
	line, err := e.out.ReadString('\n')
	if err != nil && err != io.EOF {
		e.t.Fatal(err)
	}
	return strings.TrimSuffix(line, "\n")
}

// hears is the program writing these lines next.
func (e *engine) hears(lines ...string) {
	e.t.Helper()
	for _, want := range lines {
		if got := e.line(); got != want {
			e.t.Fatalf("the program writes\n  %.400s\nwant\n  %.400s", got, want)
		}
	}
}

// ends is the program writing its last line, and nothing after it.
func (e *engine) ends(line string) {
	e.t.Helper()
	e.hears(line)
	if err := <-e.ended; err != nil {
		e.t.Fatalf("the program ended with %v", err)
	}
	if more := e.line(); more != "" {
		e.t.Fatalf("after its answer the program writes %.200s", more)
	}
}

// request is one that can be made.
func request(ctx context.Context, method, url string, body io.Reader) *http.Request {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		panic(err)
	}
	return req
}

// get is the line of a request that only looks.
func get(call int, url string) string {
	return fmt.Sprintf(`{"call":%d,"send":{"method":"GET","url":%q,"as":"company"}}`, call, url)
}
