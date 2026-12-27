package module_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// gets makes n requests at once and returns how each ended, in the order they were
// numbered by.
func gets(ctx context.Context, run *module.Run, n int, does func(int, *http.Response) error) error {
	ended := make(chan error, n)
	for i := range n {
		go func() {
			resp, err := run.HTTP("company").Do(request(ctx, "GET", fmt.Sprintf("https://api.example.com/%d", i), nil))
			if err == nil {
				err = errors.Join(does(i, resp), resp.Body.Close())
			}
			ended <- err
		}()
	}
	var all []error
	for range n {
		all = append(all, <-ended)
	}
	return errors.Join(all...)
}

// numbered is a line that names one of [gets]'s requests.
type numbered struct {
	Call int
	Send struct{ URL string }
}

func (e *engine) numbered() (call, request int) {
	e.t.Helper()
	line := e.line()
	var n numbered
	if err := json.Unmarshal([]byte(line), &n); err != nil {
		e.t.Fatalf("%.200s: %v", line, err)
	}
	if _, err := fmt.Sscanf(n.Send.URL, "https://api.example.com/%d", &request); err != nil {
		e.t.Fatalf("%.200s is no request: %v", line, err)
	}
	return n.Call, request
}

// REQUESTS OF SEVERAL GOROUTINES ARE UNDER WAY AT ONCE, 32 at the most: the engine ends
// a run that has more. Each goroutine has its own answer, in whatever order they come.
func TestRequestsGoSideBySide(t *testing.T) {
	const all, atOnce = 100, 32
	e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
		return "", gets(ctx, run, all, func(i int, resp *http.Response) error {
			if body, err := io.ReadAll(resp.Body); err != nil || string(body) != fmt.Sprint("answer ", i) {
				return fmt.Errorf("request %d has the answer %q, %w", i, body, err)
			}
			return nil
		})
	}), asked)
	of := map[int]int{}
	for range atOnce {
		call, request := e.numbered()
		of[call] = request
	}
	for sent := atOnce; len(of) > 0; {
		last := 0
		for call := range of {
			last = max(last, call)
		}
		e.says(fmt.Sprintf(`{"result":%d,"status":200,"outcome":"yes","body":"answer %d"}`, last, of[last]))
		delete(of, last)
		if sent < all {
			call, request := e.numbered()
			of[call] = request
			sent++
		}
	}
	e.ends(`{"answer":{"output":""}}`)
}

// So do the bytes that no answer has come to yet: 4 MiB together.
func TestLargeRequestsTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		large := strings.Repeat("a", 3<<20)
		e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
			ended := make(chan error, 2)
			for range 2 {
				go func() {
					_, err := run.HTTP("company").Do(request(ctx, "POST", "https://api.example.com/", strings.NewReader(large)))
					ended <- err
				}()
			}
			return "", errors.Join(<-ended, <-ended)
		}), asked)
		for call := 1; call <= 2; call++ {
			if got, want := e.line(), fmt.Sprintf(`{"call":%d,"send":`, call); !strings.HasPrefix(got, want) || len(got) < len(large) {
				t.Fatalf("the program writes %.80s, want %s", got, want)
			}
			if _, writes := e.rests(); writes {
				t.Fatal("the second is written before the first has its answer")
			}
			e.says(fmt.Sprintf(`{"result":%d,"status":204,"outcome":"yes"}`, call))
		}
		e.ends(`{"answer":{"output":""}}`)
	})
}

// NOTHING READS THAT IS OWED NOTHING. It would wait for ever, and the engine ends a
// program that does only that.
func TestNothingIsReadThatIsNotOwed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		goes := make(chan struct{})
		e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
			<-goes
			_, err := run.Recall(ctx, "a", new(int))
			<-goes
			return "", err
		}), asked)
		owes := func(owed bool) {
			t.Helper()
			if reads, _ := e.rests(); reads != owed {
				t.Fatalf("the program reads: %v, and is owed something: %v", reads, owed)
			}
		}
		owes(false)
		goes <- struct{}{}
		e.hears(`{"call":1,"read":"a"}`)
		owes(true)
		e.says(`{"result":1,"value":1}`)
		owes(false)
		goes <- struct{}{}
		e.ends(`{"answer":{"output":""}}`)
	})
}

const first = `{"result":1,"status":200,"outcome":"yes","body":"one ","more":true}`

// A LONG ANSWER IS READ PIECE BY PIECE, each asked for once the one before it is read.
func TestALongAnswer(t *testing.T) {
	read := make(chan struct{})
	e := asks(t, does(func(_ context.Context, run *module.Run) (string, error) {
		resp, err := run.HTTP("company").Get("https://api.example.com/")
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.ContentLength != -1 {
			t.Errorf("it says that %d bytes are all", resp.ContentLength)
		}
		if n, err := resp.Body.Read(nil); n != 0 || err != nil {
			t.Errorf("reading nothing is %d, %v", n, err)
		}
		begins := make([]byte, 4)
		if _, err := io.ReadFull(resp.Body, begins); err != nil {
			return "", err
		}
		<-read
		rest, err := io.ReadAll(resp.Body)
		return string(begins) + string(rest), err
	}), asked)
	e.hears(get(1, "https://api.example.com/"))
	e.says(first)
	close(read)
	e.hears(`{"call":2,"more":1}`)
	e.says(`{"result":2,"bytes":"dHdvIA==","more":true}`)
	e.hears(`{"call":3,"more":1}`)
	e.says(`{"result":3,"body":"three"}`)
	e.ends(`{"answer":{"output":"one two three"}}`)
}

// How reading it can end early: the vendor breaks off, the program has enough, or its
// time is up. The engine is told of the last two, and what is on its way by then is
// nobody's.
func TestALongAnswerIsLeft(t *testing.T) {
	type step = func(e *engine, cancel func())
	for name, c := range map[string]struct {
		read  func(*http.Response) error
		steps step
		want  string
	}{
		"it breaks off": {func(resp *http.Response) error {
			_, err := io.ReadAll(resp.Body)
			_, again := resp.Body.Read(make([]byte, 1))
			if !errors.Is(again, err) {
				return fmt.Errorf("%w, and then %w", err, again)
			}
			return err
		}, func(e *engine, _ func()) {
			e.hears(`{"call":2,"more":1}`)
			e.says(`{"result":2,"failed":"the vendor's answer broke off before its end"}`)
		}, `{"failed":"the vendor's answer broke off before its end"}`},
		"it is closed": {func(resp *http.Response) error {
			err := errors.Join(resp.Body.Close(), resp.Body.Close())
			if _, again := resp.Body.Read(make([]byte, 1)); !errors.Is(again, http.ErrBodyReadAfterClose) {
				return fmt.Errorf("once closed it reads %w", again)
			}
			return err
		}, func(e *engine, _ func()) { e.hears(`{"close":1}`) }, `{"answer":{"output":""}}`},
		"it is given up": {func(resp *http.Response) error {
			_, err := io.ReadAll(resp.Body)
			return errors.Join(err, resp.Body.Close())
		}, func(e *engine, cancel func()) {
			e.hears(`{"call":2,"more":1}`)
			cancel()
			e.hears(`{"close":1}`)
		}, `{"failed":"context canceled"}`},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e := asks(t, does(func(_ context.Context, run *module.Run) (string, error) {
				resp, err := run.HTTP("company").Do(request(ctx, "GET", "https://api.example.com/", nil))
				if err != nil {
					return "", err
				}
				return "", c.read(resp)
			}), asked)
			e.hears(get(1, "https://api.example.com/"))
			e.says(first)
			c.steps(e, cancel)
			e.ends(c.want)
		})
	}
}

// A PIECE THAT CROSSES WITH ITS CLOSE IS NOBODY'S, and frees no second place: the engine
// ends a run that then has one call too many.
func TestALatePieceIsNobodys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const places = 32
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		goes := make(chan struct{})
		e := asks(t, does(func(all context.Context, run *module.Run) (string, error) {
			resp, err := run.HTTP("company").Do(request(ctx, "GET", "https://api.example.com/", nil))
			if err != nil {
				return "", err
			}
			if _, err := io.ReadAll(resp.Body); !errors.Is(err, context.Canceled) {
				t.Errorf("it is read to %v", err)
			}
			<-goes
			return "", gets(all, run, places+1, func(int, *http.Response) error { return nil })
		}), asked)
		e.hears(get(1, "https://api.example.com/"))
		e.says(first)
		e.hears(`{"call":2,"more":1}`)
		cancel()
		e.hears(`{"close":1}`)
		e.says(`{"result":2,"body":"late"}`)
		close(goes)
		var calls []int
		for range places {
			call, _ := e.numbered()
			calls = append(calls, call)
		}
		if _, writes := e.rests(); writes {
			t.Fatalf("there are more than %d calls", places)
		}
		e.says(fmt.Sprintf(`{"result":%d,"status":204,"outcome":"yes"}`, calls[0]))
		last, _ := e.numbered()
		for _, call := range append(calls[1:], last) {
			e.says(fmt.Sprintf(`{"result":%d,"status":204,"outcome":"yes"}`, call))
		}
		e.ends(`{"answer":{"output":""}}`)
	})
}

// A HANDLER'S TIME ENDS A READ TOO, also of an answer to a request that was made with
// another context. What it has by then is an answer, since the piece on its way says
// nothing of what was done.
func TestTimeIsUpInALongAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := asks(t, does(func(_ context.Context, run *module.Run) (string, error) {
			resp, err := run.HTTP("company").Get("https://api.example.com/")
			if err != nil {
				return "", err
			}
			body, err := io.ReadAll(resp.Body)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("it is read to %v", err)
			}
			return string(body), nil
		}), fmt.Sprintf(`{"do":"tool","tool":"t","until":%q}`, time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)))
		e.hears(get(1, "https://api.example.com/"))
		e.says(first)
		e.hears(`{"call":2,"more":1}`, `{"close":1}`)
		e.ends(`{"answer":{"output":"one "}}`)
	})
}

// A PROGRAM THAT LEAVES ANSWERS UNREAD DOES NOT WAIT FOR EVER. Each such answer is a call
// the engine counts, so with 32 of them there is no room for another request. The oldest
// is then read into the program's own memory, where it still has it all.
func TestAnswersNobodyReadsMakeRoom(t *testing.T) {
	const places = 32
	e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
		var answers []*http.Response
		for range places + 1 {
			resp, err := run.HTTP("company").Do(request(ctx, "GET", "https://api.example.com/", nil))
			if err != nil {
				return "", err
			}
			answers = append(answers, resp)
		}
		oldest, err := io.ReadAll(answers[0].Body)
		return string(oldest), err
	}), asked)
	for call := 1; call <= places; call++ {
		e.hears(get(call, "https://api.example.com/"))
		e.says(strings.Replace(first, `"result":1`, fmt.Sprintf(`"result":%d`, call), 1))
	}
	// The next request has its number already, and is sent once there is room.
	e.hears(`{"call":34,"more":1}`)
	e.says(`{"result":34,"body":"two ","more":true}`)
	e.hears(`{"call":35,"more":1}`)
	e.says(`{"result":35,"body":"three"}`)
	e.hears(get(33, "https://api.example.com/"))
	e.says(`{"result":33,"status":204,"outcome":"yes"}`)
	e.ends(`{"answer":{"output":"one two three"}}`)
}

// WHAT IS GIVEN UP FREES ITS PLACE ONCE ITS RESULT IS THERE, not before: the engine
// counts it until then. What never had a place is never sent.
func TestARequestIsGivenUp(t *testing.T) {
	const places = 32
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waits := make(chan struct{})
	e := asks(t, does(func(all context.Context, run *module.Run) (string, error) {
		ended := make(chan error, 1)
		go func() {
			ended <- gets(ctx, run, places+8, func(int, *http.Response) error { return errors.New("answered") })
		}()
		err := <-ended
		if n := strings.Count(err.Error(), "context canceled"); n != places+8 {
			t.Errorf("%d of the requests were given up: %v", n, err)
		}
		close(waits)
		_, err = run.HTTP("company").Do(request(all, "GET", "https://api.example.com/after", nil))
		return "", err
	}), asked)
	for range places {
		e.numbered()
	}
	cancel()
	closed := map[string]bool{}
	for range places {
		closed[e.line()] = true
	}
	for call := 1; call <= places+8; call++ {
		if is := closed[fmt.Sprintf(`{"close":%d}`, call)]; is != (call <= places) {
			t.Errorf("call %d closed: %v", call, is)
		}
	}
	<-waits
	e.says(`{"result":7,"failed":"it was given up before it was done"}`)
	e.hears(get(places+9, "https://api.example.com/after"))
	e.says(fmt.Sprintf(`{"result":%d,"status":204,"outcome":"yes"}`, places+9))
	e.ends(`{"answer":{"output":""}}`)
}

// An answer that comes to a request nobody waits for any more has no body to leave open.
func TestALateAnswerIsNobodys(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := asks(t, does(func(all context.Context, run *module.Run) (string, error) {
		_, err := run.HTTP("company").Do(request(ctx, "GET", "https://api.example.com/1", nil))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("it ended with %v", err)
		}
		for range 32 { // every place there is
			if _, err := run.HTTP("company").Do(request(all, "GET", "https://api.example.com/2", nil)); err != nil {
				return "", err
			}
		}
		return "", nil
	}), asked)
	e.hears(get(1, "https://api.example.com/1"))
	cancel()
	e.hears(`{"close":1}`, get(2, "https://api.example.com/2"))
	e.says(first)
	for call := 2; call <= 33; call++ {
		if call > 2 {
			e.hears(get(call, "https://api.example.com/2"))
		}
		e.says(strings.Replace(first, `"result":1`, fmt.Sprintf(`"result":%d`, call), 1))
	}
	e.ends(`{"answer":{"output":""}}`)
}

func TestTheMemoryBetweenRuns(t *testing.T) {
	e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
		var zones []string
		there, err := run.Recall(ctx, "zones", &zones)
		if there || err != nil {
			return "", fmt.Errorf("where nothing is it has %v, %w", there, err)
		}
		if err := run.Remember(ctx, "zones", []string{"<a>"}); err != nil {
			return "", err
		}
		if there, err := run.Recall(ctx, "zones", &zones); !there || err != nil || fmt.Sprint(zones) != "[<a>]" {
			return "", fmt.Errorf("it has %v, %v, %w", there, zones, err)
		}
		if err := run.Remember(ctx, "zones", nil); err != nil {
			return "", err
		}
		no, ok := errors.AsType[*module.CallError](run.Remember(ctx, "", 1))
		if !ok || !no.Refused {
			return "", fmt.Errorf("without a key it is told %w", no)
		}
		if _, err := run.Recall(ctx, "zones", new(int)); err == nil {
			return "", errors.New("a text was read as a number")
		}
		return "", nil
	}), asked)
	e.hears(`{"call":1,"read":"zones"}`)
	e.says(`{"result":1,"value":null}`)
	e.hears(`{"call":2,"write":{"key":"zones","value":["<a>"]}}`)
	e.says(`{"result":2}`)
	e.hears(`{"call":3,"read":"zones"}`)
	e.says(`{"result":3,"value":["<a>"]}`)
	e.hears(`{"call":4,"write":{"key":"zones","value":null}}`)
	e.says(`{"result":4}`)
	e.hears(`{"call":5,"write":{"key":"","value":1}}`)
	e.says(`{"result":5,"refused":"a key has between 1 and 200 characters"}`)
	e.hears(`{"call":6,"read":"zones"}`)
	e.says(`{"result":6,"value":["<a>"]}`)
	e.ends(`{"answer":{"output":""}}`)
}

// THE ENGINE CAN'T BE TOLD THAT A READ OR A WRITE IS GIVEN UP, and answers it at once. So
// a program whose time is up waits for that all the same: its answer would else come
// before the result, which ends the run.
func TestAReadIsNotGivenUp(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := asks(t, does(func(_ context.Context, run *module.Run) (string, error) {
		var n int
		_, err := run.Recall(ctx, "n", &n)
		return fmt.Sprint(n), err
	}), asked)
	e.hears(`{"call":1,"read":"n"}`)
	cancel()
	e.says(`{"result":1,"value":7}`)
	e.ends(`{"answer":{"output":"7"}}`)
}

func TestTheLog(t *testing.T) {
	e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
		log := run.Log()
		log.Info("read the accounts", "count", 2, "of", "a b")
		log.With("zone", "eu").WithGroup("dns").WarnContext(ctx, "slow", "msg", "its own", slog.Group("a", "b", 1))
		log.Log(ctx, slog.LevelDebug-4, "fine")
		log.Log(ctx, slog.LevelError+4, "bad")
		log.Error(strings.Repeat("é", 2<<10))
		return "", nil
	}), asked)
	e.hears(
		`{"log":"read the accounts count=2 of=\"a b\"","level":"info"}`,
		`{"log":"slow zone=eu dns.msg=\"its own\" dns.a.b=1","level":"warn"}`,
		`{"log":"fine","level":"debug"}`,
		`{"log":"bad","level":"error"}`,
		`{"log":"`+strings.Repeat("é", 1<<10)+`","level":"error"}`,
	)
	e.ends(`{"answer":{"output":""}}`)
}
