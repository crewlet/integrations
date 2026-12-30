package growth

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"
)

// most is how much of an answer is read. Taking one apart needs many times its size, of the
// 64 MiB that a program has.
const most = 4 << 20

// Fault is an answer of Google's that is not the one asked for.
type Fault struct {
	Op      string // the method and the address, without its query
	Status  int
	Outcome module.Outcome
	Said    string

	// Reasons are Google's own words for it, such as PERMISSION_DENIED or SERVICE_DISABLED.
	Reasons []string
}

func (f *Fault) Error() string {
	return fmt.Sprintf("Google did not answer %s (%s): %s", f.Op,
		strings.Join(append([]string{strconv.Itoa(f.Status)}, f.Reasons...), " "), cmp.Or(f.Said, "it gave no reason"))
}

// Down reports whether Google may well answer later.
func (f *Fault) Down() bool { return f.Status == http.StatusTooManyRequests || f.Status >= 500 }

// Came reports whether err is an answer of Google's with that outcome.
func Came(err error, outcome module.Outcome) bool {
	f, is := errors.AsType[*Fault](err)
	return is && f.Outcome == outcome
}

// Refuse is a call that is not made, or an answer that is not shown.
func Refuse(format string, args ...any) *module.Refused {
	return &module.Refused{Said: fmt.Sprintf(format, args...)}
}

// Told is err as an agent reads it, whose own account made the call. at is what the product is
// called.
//
// A NO OF GOOGLE'S IS ABOUT WHOEVER MADE THE CALL, and what to do about it is too. So what the
// company asks has words of its own: [ToldSignedIn] where a person signed in for it, and
// [ToldReader] where its reader looks.
func Told(err error, at string) error {
	switch f, _ := errors.AsType[*Fault](err); {
	case Came(err, module.OutcomeRefused):
		return &module.Refused{Said: "Google does not let Crewlet sign in as this agent" + colon(f.Said),
			Remedy: "Look at what this agent's row on the Agents tab asks for"}
	case Came(err, module.OutcomeForbidden):
		return &module.Refused{Said: at + " does not let this agent do that" + colon(f.Said),
			Remedy: "Look at what this agent's row on the Agents tab asks for. Some methods need a higher role, which the tool operations names"}
	}
	return ToldAnyone(err, at)
}

// ToldSignedIn is err as a person reads it, of a call with the company's own sign-in. who may
// sign in there, as Google calls them.
func ToldSignedIn(err error, at, who string) error {
	switch f, _ := errors.AsType[*Fault](err); {
	case Came(err, module.OutcomeRefused):
		return &module.Refused{Said: "Google does not take the company's sign-in" + colon(f.Said),
			Remedy: "Sign in again on the connection's settings"}
	case Came(err, module.OutcomeForbidden):
		return &module.Refused{Said: at + " does not let the person who signed in do that" + colon(f.Said),
			Remedy: "Sign in as " + who + " on the connection's settings"}
	}
	return ToldAnyone(err, at)
}

// ToldReader is err as a person reads it, of a call of the company's reader ([Reader]). gives is
// what a person does so that the product shows it what the company has.
func ToldReader(err error, at string, q module.Question, gives module.Waits) error {
	switch f, _ := errors.AsType[*Fault](err); {
	case Came(err, module.OutcomeRefused):
		return &module.Refused{Said: "Google does not let Crewlet sign in as the company's reader, " + Reader(q) + colon(f.Said),
			Remedy: "Save the connection's form, which makes that account again where it is gone. If Google still says no, " +
				"turn the account on where it is off, or run Google Cloud's setup script again",
			URL: console + url.QueryEscape(q.Base.Text("identity_project"))}
	case Came(err, module.OutcomeForbidden) && f.off():
		return switchedOff(at)
	case Came(err, module.OutcomeForbidden):
		return &module.Refused{Said: at + " does not let the company's reader, " + Reader(q) + ", do that" + colon(f.Said), Remedy: gives.For, URL: gives.URL}
	}
	return ToldAnyone(err, at)
}

// ToldAnyone is err in words that fit whoever made the call: an outage, or a no to the call itself.
func ToldAnyone(err error, at string) error {
	f, is := errors.AsType[*Fault](err)
	switch {
	case !is:
		return err
	case f.Status == http.StatusTooManyRequests:
		return Refuse("%s asks for fewer calls. Try again later%s", at, colon(f.Said))
	case f.Down():
		return Refuse("%s did not answer (%d). Try again in a few minutes.", at, f.Status)
	}
	return Refuse("%s refused this%s", at, colon(cmp.Or(f.Said, strconv.Itoa(f.Status))))
}

// off reports whether Google says that the API is off in the project that the call counts for.
func (f *Fault) off() bool {
	return slices.Contains(f.Reasons, "SERVICE_DISABLED") || slices.Contains(f.Reasons, "accessNotConfigured")
}

// switchedOff is what a person reads of that.
func switchedOff(at string) *module.Refused {
	return &module.Refused{Said: "The API of " + at + " is off in the identity project.",
		Remedy: "Save the connection's form, which turns it on, and wait a few minutes"}
}

// colon is what else was said behind a colon, or a full stop where that is nothing.
func colon(said string) string {
	if said == "" {
		return "."
	}
	return ": " + said
}

// Do makes a request and reads its answer into out, which can be nil. body is nil for none.
func Do(ctx context.Context, c *http.Client, method, address string, body, out any) error {
	req, err := newRequest(ctx, method, address, body)
	if err != nil {
		return err
	}
	return send(c, req, out)
}

// Make sends a call and reads its answer into out, which can be nil.
func Make(ctx context.Context, c *http.Client, call *Call, out any) error {
	req, err := call.Request(ctx)
	if err != nil {
		return err
	}
	return send(c, req, out)
}

// newRequest is a request of Google's APIs. The engine signs it.
func newRequest(ctx context.Context, method, address string, body any) (*http.Request, error) {
	var content []byte
	if body != nil {
		var err error
		if content, err = plainly(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// send sends req and reads its answer into out.
func send(c *http.Client, req *http.Request, out any) error {
	raw, err := receive(c, req)
	if err != nil || out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber() // a float would round an ID past 2^53
	if err := d.Decode(out); err != nil {
		return fmt.Errorf("reading Google's answer to %s: %w", named(req), err)
	}
	return nil
}

// receive sends req and is all of its answer.
func receive(c *http.Client, req *http.Request) ([]byte, error) {
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		return nil, faultOf(resp, named(req), outcome)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("reading Google's answer to %s: %w", named(req), err)
	case len(raw) > most:
		return nil, Refuse("The answer has more than %d MiB. Ask for less at once.", most>>20)
	}
	return raw, nil
}

func named(req *http.Request) string { return req.Method + " " + req.URL.Host + req.URL.Path }

// plainly writes v as JSON with < and & as they are. No browser reads it.
func plainly(v any) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return bytes.TrimSpace(out.Bytes()), err
}

// faultOf reads an error of Google's: that of its newer APIs, that of its older ones, or that of
// the place where tokens come from.
func faultOf(resp *http.Response, op string, outcome module.Outcome) *Fault {
	f := &Fault{Op: op, Status: resp.StatusCode, Outcome: outcome}
	var answer struct {
		Error json.RawMessage `json:"error"`
		Said  string          `json:"error_description"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil || len(answer.Error) == 0 {
		return f // an answer that is no JSON has no words of Google's
	}
	var in struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Details []struct {
			Reason string `json:"reason"`

			// Google Ads says here what is wrong, and above only that something is.
			Errors []struct {
				Code    map[string]string `json:"errorCode"`
				Message string            `json:"message"`
			} `json:"errors"`
		} `json:"details"`
		Errors []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
	}
	if json.Unmarshal(answer.Error, &in) != nil {
		var word string
		if json.Unmarshal(answer.Error, &word) == nil && word != "" {
			f.Reasons = []string{word}
		}
		f.Said = Line(answer.Said, 400)
		return f
	}
	f.Said = Line(in.Message, 400)
	add := func(reason string) {
		if reason != "" {
			f.Reasons = append(f.Reasons, reason)
		}
	}
	add(in.Status)
	var each []string
	for _, d := range in.Details {
		add(d.Reason)
		for _, e := range d.Errors {
			each = append(each, e.Message)
			for _, name := range slices.Sorted(maps.Keys(e.Code)) {
				add(e.Code[name])
			}
		}
	}
	if said := Line(strings.Join(each, " "), 400); said != "" {
		f.Said = said
	}
	for _, e := range in.Errors {
		add(e.Reason)
	}
	return f
}

// Line is text in one line of at most n characters.
func Line(text string, n int) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return text
}
