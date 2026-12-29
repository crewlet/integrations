package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// fetching is a program for the board that looks up what an event leaves out.
func fetching(fetch func(context.Context, *module.Run, module.FetchQuestion) (module.FetchAnswer, error)) module.Program {
	p := boards(has[module.MissedQuestion]([]module.Try(nil)), has[module.ResendQuestion](module.ResendAnswer{}))
	p.Fetch = fetch
	return p
}

// fetchingBoard is the board whose late cards come without their words.
func fetchingBoard(t *testing.T) string {
	return definedFrom(t, board, "    - when: {type: card.late}\n", "    - when: {type: card.late}\n      fetch: {by: program}\n")
}

// late is what the vendor sends of a card that is late.
func late() module.Delivery {
	return module.Delivery{
		Headers: map[string]string{"x-board-delivery": "d-1", "X-Board-Token": "the-hooks-secret", "User-Agent": "Board/1"},
		Query:   map[string]string{"site": "acme"},
		Body:    json.RawMessage(`{"type":"card.late","card":{"id":"7","owner":"u-ada"}}`),
	}
}

// WHAT AN EVENT LEAVES OUT: the program gets the event's place and what the vendor sent,
// WITHOUT WHAT PROVES IT, asks the vendor as the company, and the test has what the engine
// would.
func TestWhatAnEventLeavesOutIsLookedUp(t *testing.T) {
	program := fetching(func(ctx context.Context, run *module.Run, q module.FetchQuestion) (answer module.FetchAnswer, err error) {
		if left := time.Until(q.Until); left > 30*time.Second || left < 20*time.Second {
			t.Errorf("it has %s, want 30s", left)
		}
		if want := map[string]string{"X-Board-Delivery": "d-1"}; q.Event != 1 || !maps.Equal(q.Delivery.Headers, want) || q.Delivery.Query["site"] != "acme" {
			t.Errorf("it is asked about %+v", q)
		}
		var sent struct {
			Card struct{ ID string }
		}
		if err = json.Unmarshal(q.Delivery.Body, &sent); err != nil {
			return answer, err
		}
		var card struct {
			Text string `json:"text"`
		}
		err = asksOf(ctx, run, "company", http.MethodGet, "https://api.board.example.com/v1/cards/"+sent.Card.ID, nil, &card)
		return module.FetchAnswer{Fetched: card}, err
	})
	engine, _ := boardedAt(t, fetchingBoard(t), program, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization") + " " + r.URL.Path; got != "Bearer company-key /v1/cards/7" {
			t.Errorf("the vendor is asked %q", got)
		}
		_, _ = w.Write([]byte(`{"text":"Order the mugs."}`))
	})
	if got, err := engine.Fetch(late()); err != nil || string(got) != `{"text":"Order the mugs."}` {
		t.Errorf("it has fetched %s, %v", got, err)
	}
}

// WHAT THE ENGINE DOES NOT TAKE FOR AN ANSWER, a test does not either.
func TestAnAnswerAboutAnEventTheEngineWouldNotTake(t *testing.T) {
	gives := func(v any) module.Program {
		return fetching(func(context.Context, *module.Run, module.FetchQuestion) (module.FetchAnswer, error) {
			return module.FetchAnswer{Fetched: v}, nil
		})
	}
	of := func(n int) map[string]string { return map[string]string{"t": strings.Repeat("x", n-len(`{"t":""}`))} }
	for name, c := range map[string]struct {
		program module.Program
		want    string
	}{
		"as much as may be":    {gives(of(64 << 10)), ""},
		"more than that":       {gives(of(64<<10 + 1)), "it has fetched 65537 bytes, and the most is 65536"},
		"nothing":              {gives(nil), "it needs fetched, an object"},
		"a text":               {gives("Order the mugs."), "it needs fetched, an object"},
		"an object of nothing": {gives(map[string]string{}), ""},
	} {
		engine, _ := boardedAt(t, fetchingBoard(t), c.program, nobody)
		if _, err := engine.Fetch(late()); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	engine, _ := boardedAt(t, fetchingBoard(t), fetching(func(context.Context, *module.Run, module.FetchQuestion) (module.FetchAnswer, error) {
		return module.FetchAnswer{Fetched: of(20)}, &module.Refused{Said: "The card is gone."}
	}), nobody)
	got, err := engine.Fetch(late())
	if refused, is := errors.AsType[*module.Refused](err); !is || refused.Said != "The card is gone." || got != nil {
		t.Errorf("a refusal comes back as %s, %v", got, err)
	}
}

// THE ENGINE ASKS ONLY ABOUT AN EVENT THAT SAYS SO, and so does the kit.
func TestTheEngineAsksForNothingElseThatAnEventLeavesOut(t *testing.T) {
	never := func(context.Context, *module.Run, module.FetchQuestion) (module.FetchAnswer, error) {
		t.Error("the program is asked")
		return module.FetchAnswer{}, nil
	}
	fetches, _ := boardedAt(t, fetchingBoard(t), fetching(never), nobody)
	none, _ := boardedAt(t, board, fetching(nil), nobody)
	for _, c := range []struct {
		engine *moduletest.Engine
		body   string
		want   string
	}{
		{none, `{"type":"card.late"}`, "no event has fetch: {by: program}, so the engine does not ask for it. " + tries},
		{fetches, `{"type":"card.given"}`, "the delivery is webhook.events[0], which has no fetch: {by: program}, so the engine does not ask for it. " + tries},
		{fetches, `{"type":"card.lost"}`, "the delivery is none of webhook.events, so the engine does nothing with it"},
		{fetches, `card=7`, "the engine takes no delivery whose body is not JSON"},
	} {
		if _, err := c.engine.Fetch(module.Delivery{Body: json.RawMessage(c.body)}); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", c.body, err, c.want)
		}
	}
}
