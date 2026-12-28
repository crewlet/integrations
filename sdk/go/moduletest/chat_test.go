package moduletest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	lounge    = "testdata/lounge.yaml"
	loungeAPI = "https://api.lounge.example.com/"
)

// lounges is the engine for the lounge, with one agent.
func lounges(t testing.TB, file string, p moduletest.Program, vendor http.Handler) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, file, p, vendor)
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	return engine
}

// recalls is a program that has these messages, whatever the thread.
func recalls(answer module.ChatThreadAnswer) module.Program {
	return module.Program{ChatThread: has[module.ChatThreadQuestion](answer)}
}

// WHAT WAS SAID IN A THREAD, as a module's own test goes through it: the program asks its
// vendor as the agent, and the test has what the engine would.
func TestWhatWasSaidInAThread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := module.Program{ChatThread: func(ctx context.Context, run *module.Run, q module.ChatThreadQuestion) (answer module.ChatThreadAnswer, err error) {
			if left := time.Until(q.Until); left != 5*time.Second || q.Most != 100 || q.Agent.Name != "Ada" {
				t.Errorf("%s has %s for %d messages, want 5s for 100", q.Agent.Name, left, q.Most)
			}
			at := url.Values{"channel": {q.Channel}, "under": {q.Thread}}
			err = asksOf(ctx, run, "agent", http.MethodGet, loungeAPI+"threads?"+at.Encode(), nil, &answer)
			return answer, err
		}}
		var asked []string
		engine := lounges(t, lounge, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.Header.Get("Authorization")+" "+r.URL.String())
			_ = json.NewEncoder(w).Encode(map[string]any{"older": 3, "short": true, "messages": []any{
				map[string]any{"id": "2.0", "by": "u-7", "text": "The build\nis red.", "files": []string{"log\n.txt"}},
				map[string]any{"id": "2.4", "name": " Deploy\tbot ", "text": "Rolled back."},
			}})
		}))
		got, err := engine.ChatThread("ada", "C-1", "2.0")
		want := module.ChatThreadAnswer{Older: 3, Short: true, Messages: []module.ChatMessage{
			{ID: "2.0", By: "u-7", Text: "The build\nis red.", Files: []string{"log .txt"}}, {ID: "2.4", Name: "Deploy bot", Text: "Rolled back."},
		}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("the thread is\n  %+v, %v\nwant\n  %+v", got, err, want)
		}
		if want := []string{"Bearer adas-token " + loungeAPI + "threads?channel=C-1&under=2.0"}; !slices.Equal(asked, want) {
			t.Errorf("the vendor is asked %q, want %q", asked, want)
		}
	})
}

// WHAT THE ENGINE WOULD NOT TAKE FAILS A TEST, by a sentence that says why, and a refusal is
// the account's.
func TestAThreadThatIsNotTaken(t *testing.T) {
	one := func(m module.ChatMessage) moduletest.Program {
		return recalls(module.ChatThreadAnswer{Messages: []module.ChatMessage{m}})
	}
	whole := module.ChatMessage{ID: "2.0", By: "u-7", Text: strings.Repeat("é", 1<<16), Files: slices.Repeat([]string{"a"}, 500)}
	for _, c := range []struct {
		want    string
		program moduletest.Program
	}{
		{"", recalls(module.ChatThreadAnswer{})},
		{"", one(whole)},
		{"", recalls(module.ChatThreadAnswer{Messages: slices.Repeat([]module.ChatMessage{{ID: "2.0", By: "u-7"}}, 100)})},
		{"it has 101 messages, and was asked for 100: keep the first and the newest, and count the others as older",
			recalls(module.ChatThreadAnswer{Messages: slices.Repeat([]module.ChatMessage{{ID: "2.0", By: "u-7"}}, 101)})},
		{"it leaves out fewer than no messages", recalls(module.ChatThreadAnswer{Older: -1})},
		{`it has a message whose id is ""`, one(module.ChatMessage{By: "u-7"})},
		{"the message 2.0 does not say who wrote it: by, the account, or name where none did", one(module.ChatMessage{ID: "2.0", Name: "\n"})},
		{"the message 2.0 does not say who wrote it: by, the account, or name where none did", one(module.ChatMessage{ID: "2.0", By: "u\n7", Name: "Bo"})},
		{"the message 2.0 has 65537 characters, and the most is 65536", one(module.ChatMessage{ID: "2.0", By: "u-7", Text: whole.Text + "é"})},
		{"the message 2.0 has 501 files, and the most is 500", one(module.ChatMessage{ID: "2.0", By: "u-7", Files: slices.Repeat([]string{"a"}, 501)})},
		{`unknown object member name "users"`, script(`{"answer":{"users":[]}}`)},
	} {
		_, err := lounges(t, lounge, c.program, http.HandlerFunc(nobody)).ChatThread("ada", "C-1", "2.0")
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), "the engine does not take the answer: ") || !strings.HasSuffix(err.Error(), c.want)) {
			t.Errorf("the engine says\n  %v\nwant\n  %s", err, c.want)
		}
	}
	_, err := lounges(t, lounge, script(`{"answer":{"refused":{"said":"Ada is not in this channel."}}}`), http.HandlerFunc(nobody)).ChatThread("ada", "C-1", "2.0")
	if err == nil || err.Error() != "Ada is not in this channel." {
		t.Errorf("a refusal is %v", err)
	}
}

// AN ID THAT IS NOT THE EVENTS' puts the first message of a thread among the others, which
// nobody would see: the test's log says so.
func TestAThreadWithoutItsFirstMessage(t *testing.T) {
	log := &logged{TB: t}
	engine := lounges(log, lounge, recalls(module.ChatThreadAnswer{Messages: []module.ChatMessage{{ID: "m-1", By: "u-7"}}}), http.HandlerFunc(nobody))
	if _, err := engine.ChatThread("ada", "C-1", "2.0"); err != nil {
		t.Fatal(err)
	}
	const says = `none of these messages has the id "2.0", so the agent is told that the one they are under is gone`
	if !slices.Contains(log.lines, says) {
		t.Errorf("the log has %q, and not %q", log.lines, says)
	}
	log.lines = nil
	if _, err := engine.ChatThread("ada", "C-1", "m-1"); err != nil || slices.ContainsFunc(log.lines, func(s string) bool { return strings.HasPrefix(s, "none of") }) {
		t.Errorf("the first one is there, and the log has %q, %v", log.lines, err)
	}
}

// WHAT THE ENGINE NEVER ASKS, a test is told of before the program has it.
func TestAThreadThatIsNotAskedFor(t *testing.T) {
	never := module.Program{ChatThread: func(context.Context, *module.Run, module.ChatThreadQuestion) (module.ChatThreadAnswer, error) {
		t.Error("the program is asked")
		return module.ChatThreadAnswer{}, nil
	}}
	engine := lounges(t, lounge, never, http.HandlerFunc(nobody))
	engine.Agents["off"] = &moduletest.Agent{Given: module.Values{"token": "t"}, Off: true}
	other := shelves(t, shelf, shelved(module.Code{}), http.HandlerFunc(nobody))
	for _, c := range []struct {
		engine                       *moduletest.Engine
		agent, channel, thread, want string
	}{
		{other, "ada", "C-1", "2.0", "jobs.chat.thread is not by: program, so the engine does not ask for it"},
		{engine, "ada", "", "2.0", "the engine asks for the thread under one message of a channel, and always names both"},
		{engine, "ada", "C-1", "", "the engine asks for the thread under one message of a channel, and always names both"},
		{engine, "off", "C-1", "2.0", "the connection is turned off for off, so nothing is done there as this agent"},
	} {
		if _, err := c.engine.ChatThread(c.agent, c.channel, c.thread); err == nil || err.Error() != c.want {
			t.Errorf("the engine says\n  %v\nwant\n  %s", err, c.want)
		}
	}
}
