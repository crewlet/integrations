package growth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Reading is a call that only reads, and what an agent gets of its answer.
type Reading struct {
	Call *Call
	From float64 // where a long answer goes on

	// Cut takes out what is not the agent's to see. Nil leaves all of it. The answer is what
	// Google's JSON is, mostly a map[string]any, and a string for an [Operation.Text].
	Cut func(answer any) (any, error)

	// Secrets are the fields whose values nobody reads, wherever in the answer they stand.
	Secrets []string

	// Told is an error of Google's as the agent reads it. Nil takes [Told], whose words are for
	// an agent that signs in as itself.
	Told func(error) error
}

// Read makes the call as the agent, and is Google's JSON in one line, or its text where that is
// what it answers, or the piece of either that begins at From.
func (c *Catalog) Read(ctx context.Context, run *module.Run, r Reading) (string, error) {
	req, err := r.Call.Request(ctx)
	if err != nil {
		return "", err
	}
	answer, err := r.ask(run.HTTP(r.Call.Op.As), req)
	switch {
	case err != nil && r.Told != nil:
		return "", r.Told(err)
	case err != nil:
		return "", Told(err, c.At)
	}
	if r.Cut != nil {
		if answer, err = r.Cut(answer); err != nil {
			return "", err
		}
	}
	if text, is := answer.(string); is && r.Call.Op.Text {
		return Window(r.Call.Op.ID, []byte(text), int(r.From)), nil
	}
	text, err := plainly(withheld(answer, r.Secrets))
	if err != nil {
		return "", err
	}
	return Window(r.Call.Op.ID, text, int(r.From)), nil
}

// ask sends req and is what Google answers, an empty object where that is nothing.
func (r Reading) ask(c *http.Client, req *http.Request) (any, error) {
	if r.Call.Op.Text {
		text, err := receive(c, req)
		return string(text), err
	}
	var answer any = map[string]any{}
	err := send(c, req, &answer)
	return answer, err
}

// withheld is v with the values of these fields taken out, at any depth.
func withheld(v any, secrets []string) any {
	switch v := v.(type) {
	case []any:
		for i := range v {
			v[i] = withheld(v[i], secrets)
		}
	case map[string]any:
		for name := range v {
			if slices.Contains(secrets, LowerCamel(name)) {
				v[name] = "[withheld by Crewlet]"
				continue
			}
			v[name] = withheld(v[name], secrets)
		}
	}
	return v
}

// Window is the piece of an answer that begins there, below a line that says what it is and
// how to go on.
func Window(of string, answer []byte, from int) string {
	head := []string{of}
	first := min(max(from, 0), len(answer))
	for first < len(answer) && !utf8.RuneStart(answer[first]) {
		first++
	}
	last := min(first+piece, len(answer))
	for last < len(answer) && !utf8.RuneStart(answer[last]) {
		last--
	}
	switch {
	case from > 0 && first == len(answer):
		head = append(head, fmt.Sprintf("there is nothing from %d on: the answer has %d", from, len(answer)))
	case last < len(answer):
		head = append(head, fmt.Sprintf("this is %d to %d of %d: go on with from %d", first, last, len(answer), last))
	case from > 0:
		head = append(head, fmt.Sprintf("this is %d to %d, the end", first, last))
	}
	return strings.Join(head, "; ") + "\n" + string(answer[first:last])
}

// said is a value of Google's as a person reads it, and empty for none.
func said(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	}
	text, err := plainly(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(bytes.TrimSpace(text))
}
