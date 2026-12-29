package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	origin = "https://api.ads.apple.com"
	home   = "https://ads.apple.com"

	// users and settings are where a person gives the API user a role and it its key.
	users    = "Account Settings > User Management"
	settings = "Account Settings > API"
)

// api is Apple's API, as the company's API user.
type api struct {
	run  *module.Run
	http *http.Client
	now  time.Time

	left atomic.Pointer[allowance]
}

func apiOf(run *module.Run, now time.Time) *api {
	return &api{run: run, http: run.HTTP("company"), now: now}
}

// fault is an answer of Apple's that is not the one asked for.
type fault struct {
	op      string
	status  int
	outcome module.Outcome
	code    string // Apple's own word for it, empty where it gave none
	said    string

	// token says that Apple refused what the engine asks for a token with, before the request.
	token bool
}

func (f *fault) Error() string {
	return fmt.Sprintf("Apple did not answer %s (%s): %s", f.op,
		strings.TrimSpace(strconv.Itoa(f.status)+" "+f.code), cmp.Or(f.said, "it gave no reason"))
}

// down reports whether Apple may well answer later.
func (f *fault) down() bool { return f.status == http.StatusTooManyRequests || f.status >= 500 }

// person is what somebody has to do about it, and nil where Apple is only down.
func (f *fault) person() *module.Refused {
	switch {
	case f.down():
		return nil
	case f.token:
		return &module.Refused{Said: "Apple does not take the key: its public half was removed or replaced, an ID is wrong, or this server's clock is off.",
			Remedy: "Sign in as the API user and compare the public key and all three IDs under " + settings + ". Then look at the server's clock", URL: home}
	case f.status == http.StatusUnauthorized:
		return &module.Refused{Said: "Apple does not know this API user any more, or it has no role that may use the API.",
			Remedy: "Give it a role with API access under " + users, URL: home}
	case f.status == http.StatusForbidden:
		return &module.Refused{Said: "The API user's role does not allow this at Apple" + colon(f.said),
			Remedy: "Give it a role that does under " + users, URL: home}
	}
	return &module.Refused{Said: "Apple Ads refused this: " + cmp.Or(f.said, strings.TrimSpace(strconv.Itoa(f.status)+" "+f.code))}
}

// colon is what else was said behind a colon, or a full stop where that is nothing.
func colon(said string) string {
	if said == "" {
		return "."
	}
	return ": " + said
}

// told is err as an agent reads it: what Apple said, or that Apple did not answer.
func told(err error) error {
	f, ok := errors.AsType[*fault](err)
	if !ok {
		return err
	}
	if r := f.person(); r != nil {
		return r
	}
	if f.status == http.StatusTooManyRequests {
		return refuse("Apple asks for fewer calls. Try again in a few minutes.")
	}
	return refuse("Apple Ads did not answer (%d). Try again in a few minutes.", f.status)
}

// refuse is a call that is not made, or an answer that is not shown.
func refuse(format string, args ...any) *module.Refused {
	return &module.Refused{Said: fmt.Sprintf(format, args...)}
}

// open makes a request that only reads, in an ad account or in none, and is its answer. The
// caller closes it.
func (a *api) open(ctx context.Context, method, path string, query url.Values, account string, body any) (*http.Response, error) {
	req, err := requestTo(ctx, method, path, query, account, body)
	if err != nil {
		return nil, err
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	a.counts(resp.Header)
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		defer resp.Body.Close()
		return nil, faultOf(resp, method+" "+path, outcome)
	}
	return resp, nil
}

// requestTo is a request of the API. The engine signs it.
func requestTo(ctx context.Context, method, path string, query url.Values, account string, body any) (*http.Request, error) {
	at := origin + path
	if len(query) > 0 {
		at += "?" + query.Encode()
	}
	var content []byte
	if body != nil {
		var err error
		if content, err = plainly(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, at, bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if account != "" {
		req.Header.Set("X-AP-Context", "adAccountId="+account)
	}
	return req, nil
}

// plainly writes v as JSON with < and & as they are. No browser reads it.
func plainly(v any) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return bytes.TrimSpace(out.Bytes()), err
}

func faultOf(resp *http.Response, op string, outcome module.Outcome) *fault {
	f := &fault{op: op, status: resp.StatusCode, outcome: outcome}
	var answer struct {
		Error json.RawMessage `json:"error"`
		saying
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil {
		return f // an answer that is no JSON has no words of Apple's
	}
	in := answer.saying
	if len(answer.Error) > 0 && json.Unmarshal(answer.Error, &in) != nil {
		// Where Apple gives out tokens, the error is a word and not an object.
		_ = json.Unmarshal(answer.Error, &f.code)
		f.token = outcome == module.OutcomeRefused
		return f
	}
	f.code, f.said = in.Code, inLine(in.Message, 400)
	return f
}

// saying is Apple's word and sentence for what it did not do.
type saying struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// get reads path into out.
func (a *api) get(ctx context.Context, path, account string, out any) error {
	return a.into(ctx, http.MethodGet, path, account, nil, out)
}

// into makes a request that only reads, and reads its answer into out.
func (a *api) into(ctx context.Context, method, path, account string, body, out any) error {
	resp, err := a.open(ctx, method, path, nil, account, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	d := json.NewDecoder(resp.Body)
	d.UseNumber() // a float would round an amount, and an ID past 2^53
	if err := d.Decode(out); err != nil {
		return fmt.Errorf("reading Apple's answer to %s %s: %w", method, path, err)
	}
	return nil
}

// page is how many things a page of Apple's lists has at the most.
const page = 1000

// every reads all that a query lists, page after page, until each says no. more is whether
// it had more pages than most.
func every[T any](ctx context.Context, a *api, path, account string, filters []any, most int, each func(T) (bool, error)) (more bool, err error) {
	for n := range most {
		body := map[string]any{"pagination": map[string]any{"offset": n * page, "pageSize": page}}
		if len(filters) > 0 {
			body["filters"] = filters
		}
		var answer struct {
			Result []T `json:"result"`
		}
		if err := a.into(ctx, http.MethodPost, path, account, body, &answer); err != nil {
			return false, err
		}
		for _, one := range answer.Result {
			if on, err := each(one); err != nil || !on {
				return false, err
			}
		}
		if len(answer.Result) < page {
			return false, nil
		}
	}
	return true, nil
}

// equals is a filter of a query.
func equals(field string, value any) map[string]any {
	return map[string]any{"field": field, "operator": "EQUALS", "value": value}
}

// text is an ID or an amount, which Apple writes as a text in one place and as a number in
// another.
type text string

func (t *text) UnmarshalJSON(from []byte) error {
	if len(from) > 0 && from[0] == '"' {
		return json.Unmarshal(from, (*string)(t))
	}
	if *t = text(from); *t == "null" {
		*t = ""
	}
	return nil
}

// allowance is how many calls the API user has left before Apple counts anew.
type allowance struct {
	Limit int       `json:"limit"`
	Left  int       `json:"left"`
	Until time.Time `json:"until"`
}

// counts notes what an answer's headers say is left.
func (a *api) counts(h http.Header) {
	limit, err1 := strconv.Atoi(h.Get("RateLimit-Limit"))
	left, err2 := strconv.Atoi(h.Get("RateLimit-Remaining"))
	reset, err3 := strconv.Atoi(h.Get("RateLimit-Reset"))
	if errors.Join(err1, err2, err3) == nil && limit > 0 && reset >= 0 {
		a.left.Store(&allowance{Limit: limit, Left: left, Until: a.now.Add(time.Duration(reset) * time.Second)})
	}
}

// kept is the part of the calls that agents' reads leave for what is changed: a tenth.
const kept = 10

// spare refuses a read that would take of the calls kept back, as far as this node knows of
// them.
func (a *api) spare(ctx context.Context) error {
	var left allowance
	there, err := a.run.Recall(ctx, "calls", &left)
	if err != nil || !there || !a.now.Before(left.Until) {
		return nil //nolint:nilerr // The memory only saves calls. Nothing rests on it.
	}
	if left.Left*kept <= left.Limit {
		return refuse("The company has %d of its %d calls left at Apple for now, and those are kept for changes. Try again in %s.",
			left.Left, left.Limit, max(left.Until.Sub(a.now), time.Second).Round(time.Second))
	}
	return nil
}

// spent remembers how many calls are left, for [api.spare].
func (a *api) spent(ctx context.Context) {
	if left := a.left.Load(); left != nil {
		a.remember(ctx, "calls", left)
	}
}

// remember keeps value for later runs. What can't be kept is read again.
func (a *api) remember(ctx context.Context, key string, value any) {
	if err := a.run.Remember(ctx, key, value); err != nil {
		a.run.Log().DebugContext(ctx, "not remembered", "key", key, "why", err)
	}
}

// inLine is text in one line of at most n characters.
func inLine(text string, n int) string {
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
