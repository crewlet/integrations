package moduletest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The bounds of a question about what an event leaves out, and of its answer in bytes.
const (
	fetchWithin = 30 * time.Second
	mostFetched = 1 << 16
)

// event is one of a webhook's.
type event struct {
	When  condition
	Fetch struct{ By string }
}

// fetches is whether the program looks up more about any of h's events.
func (h *webhook) fetches() bool {
	return slices.ContainsFunc(h.Events, func(e event) bool { return e.Fetch.By == byProgram })
}

var headersRead = regexp.MustCompile(`\bheader\.([A-Za-z0-9-]+)`)

func (h *webhook) UnmarshalYAML(n *yaml.Node) error {
	type plain webhook
	if err := n.Decode((*plain)(h)); err != nil {
		return err
	}
	var note func(*yaml.Node)
	note = func(n *yaml.Node) {
		for _, m := range headersRead.FindAllStringSubmatch(n.Value, -1) {
			h.reads = append(h.reads, m[1])
		}
		for _, in := range n.Content {
			note(in)
		}
	}
	note(n)
	return nil
}

// Fetch has the program look up what the event of this delivery leaves out, which is the
// first whose `when` holds, and gives what `fetched.<path>` then reads. Of d's headers the
// program gets those that the definition reads, and never the one that proves a delivery.
//
// What the event wakes and tells is the definition's alone, and `crewlet module try` shows it.
func (e *Engine) Fetch(d module.Delivery) (json.RawMessage, error) {
	e.t.Helper()
	hook, body := &e.def.Webhook, decoded(d.Body)
	if !hook.fetches() {
		return nil, errors.New("no event has fetch: {by: program}, so the engine does not ask for it. " + tries)
	}
	if body == nil {
		return nil, errors.New("the engine takes no delivery whose body is not JSON")
	}
	header := func(name string) (string, bool) {
		for is, v := range d.Headers {
			if strings.EqualFold(is, name) {
				return v, true
			}
		}
		return "", false
	}
	query := func(name string) (string, bool) { v, is := d.Query[name]; return v, is }
	m := message{body: body, header: header, query: query}
	i := slices.IndexFunc(hook.Events, func(e event) bool { return e.When.holds(m) })
	switch {
	case i < 0:
		return nil, errors.New("the delivery is none of webhook.events, so the engine does nothing with it")
	case hook.Events[i].Fetch.By != byProgram:
		return nil, fmt.Errorf("the delivery is webhook.events[%d], which has no fetch: {by: program}, so the engine does not ask for it. "+tries, i)
	}
	asked := module.Delivery{Headers: map[string]string{}, Query: d.Query, Body: d.Body}
	for _, name := range hook.reads {
		if v, sent := header(name); sent && !strings.EqualFold(name, hook.Proof.Header) {
			asked.Headers[name] = v
		}
	}
	r := &run{Engine: e, do: "fetch", within: fetchWithin, memory: &e.memory}
	var answer struct {
		Fetched json.RawMessage `json:"fetched"`
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(map[string]any{"event": i, "delivery": asked}, &answer); err != nil {
		return nil, err
	}
	switch {
	case answer.Refused != nil:
		return nil, e.refused(answer.Refused)
	case len(answer.Fetched) > mostFetched:
		return nil, untaken("it has fetched %d bytes, and the most is %d: leave out what the event does not read", len(answer.Fetched), mostFetched)
	case !bytes.HasPrefix(bytes.TrimSpace(answer.Fetched), []byte("{")):
		return nil, untaken("it needs fetched, an object")
	}
	return answer.Fetched, nil
}
