package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	origin   = "https://api.appstoreconnect.apple.com"
	home     = "https://appstoreconnect.apple.com/"
	teamKeys = "https://appstoreconnect.apple.com/access/integrations/api"
)

// api is Apple's API, its requests signed with one agent's key.
type api struct {
	run  *module.Run
	http *http.Client
	now  time.Time

	// key is the key's ID. What is learnt with a key is remembered under it.
	key string

	left atomic.Pointer[allowance]
}

func apiOf(run *module.Run, key string, now time.Time) *api {
	return &api{run: run, http: run.HTTP("agent"), key: key, now: now}
}

// fault is an answer of Apple's that is not the one asked for.
type fault struct {
	op      string
	status  int
	outcome module.Outcome
	code    string // Apple's own word for it, empty where it gave none
	said    string

	// ahead is how far the engine's clock is before Apple's, and negative where it is behind.
	ahead time.Duration
}

// skew is the least difference between two clocks that a refused key is laid to. A question
// takes up to a minute, and its time is the one at which it began.
const skew = 3 * time.Minute

func (f *fault) Error() string {
	return fmt.Sprintf("Apple did not answer %s (%s): %s", f.op,
		strings.TrimSpace(strconv.Itoa(f.status)+" "+f.code), cmp.Or(f.said, "it gave no reason"))
}

// is reports whether Apple's code is that one, or a more specific one of it.
func (f *fault) is(code string) bool { return f.code == code || strings.HasPrefix(f.code, code+".") }

// noRole reports whether the key's role is why. Any other 403, such as one for an agreement
// or for what the team has not turned on, says nothing about the role.
func (f *fault) noRole() bool { return f.status == http.StatusForbidden && f.is("FORBIDDEN_ERROR") }

// down reports whether Apple may well answer later.
func (f *fault) down() bool { return f.status == http.StatusTooManyRequests || f.status >= 500 }

// person is what somebody has to do about it, and nil where Apple is only down.
func (f *fault) person() *module.Refused {
	switch {
	case f.down():
		return nil
	case f.is("FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED"):
		return &module.Refused{Said: "Apple answers nobody of this team before its Account Holder accepts the latest agreement.",
			Remedy: "Sign in as the Account Holder and accept it, on the home page or under Business", URL: home}
	case f.status == http.StatusUnauthorized && f.ahead.Abs() >= skew:
		way := "ahead of"
		if f.ahead < 0 {
			way = "behind"
		}
		return &module.Refused{Said: fmt.Sprintf("Apple does not take the key's signature, and the clock of this Crewlet server is %d minutes %s Apple's.",
			int(f.ahead.Abs().Minutes()), way), Remedy: "Set the server's clock, best from a time server. Then test again"}
	case f.status == http.StatusUnauthorized:
		return &module.Refused{Said: "Apple does not take the key: it was revoked, or its Key ID or the team's Issuer ID is wrong.",
			Remedy: "Compare both with the key's row under Team Keys, and make another where it was revoked", URL: teamKeys}
	case f.noRole():
		return &module.Refused{Said: "The key's role does not allow this at Apple.",
			Remedy: "Make a key with a role that does. Apple can't change the role of a key", URL: teamKeys}
	}
	return &module.Refused{Said: "App Store Connect refused this: " + cmp.Or(f.said, strings.TrimSpace(strconv.Itoa(f.status)+" "+f.code))}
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
		return refuse("This key has made all the calls that Apple takes from it in an hour. Try again later in the hour.")
	}
	return refuse("App Store Connect did not answer (%d). Try again in a few minutes.", f.status)
}

// refuse is a call that is not made, or an answer that is not shown.
func refuse(format string, args ...any) *module.Refused {
	return &module.Refused{Said: fmt.Sprintf(format, args...)}
}

// open reads path, and is its answer. The caller closes it.
func (a *api) open(ctx context.Context, path string, query url.Values, accept string) (*http.Response, error) {
	at := origin + path
	if len(query) > 0 {
		at += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", cmp.Or(accept, "application/json"))
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	a.counts(resp.Header.Get("X-Rate-Limit"))
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		defer resp.Body.Close()
		f := faultOf(resp, "GET "+path, outcome)
		if theirs, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
			f.ahead = a.now.Sub(theirs)
		}
		return nil, f
	}
	return resp, nil
}

func faultOf(resp *http.Response, op string, outcome module.Outcome) *fault {
	f := &fault{op: op, status: resp.StatusCode, outcome: outcome}
	var answer struct {
		Errors []struct {
			Code   string `json:"code"`
			Title  string `json:"title"`
			Detail string `json:"detail"`
		} `json:"errors"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil {
		return f // an answer that is no JSON has no words of Apple's
	}
	var words []string
	for _, e := range answer.Errors {
		f.code = cmp.Or(f.code, e.Code)
		if w := cmp.Or(e.Detail, e.Title); w != "" {
			words = append(words, w)
		}
	}
	f.said = strings.Join(words, " ")
	return f
}

// get reads path into out.
func (a *api) get(ctx context.Context, path string, query url.Values, out any) error {
	resp, err := a.open(ctx, path, query, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("reading Apple's answer to GET %s: %w", path, err)
	}
	return nil
}

// allowance is how many calls a key has left in its hour.
type allowance struct {
	Limit int       `json:"limit"`
	Left  int       `json:"left"`
	Read  time.Time `json:"read"`
}

var allowed = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`user-hour-(lim|rem):([0-9]+)`) })

// counts notes what an answer's header says is left, such as "user-hour-lim:3500;user-hour-rem:500;".
func (a *api) counts(header string) {
	left := allowance{Read: a.now}
	for _, m := range allowed().FindAllStringSubmatch(header, -1) {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			return
		}
		if m[1] == "lim" {
			left.Limit = n
		} else {
			left.Left = n
		}
	}
	if left.Limit > 0 {
		a.left.Store(&left)
	}
}

// kept is the part of a key's calls that its agent's reads leave for the ones that an
// administrator allows: a tenth.
const kept = 10

// spare refuses a read that would take of the calls kept back, as far as this node knows of
// them.
func (a *api) spare(ctx context.Context) error {
	var left allowance
	there, err := a.run.Recall(ctx, "calls/"+a.key, &left)
	if err != nil || !there || a.now.Sub(left.Read) > time.Hour {
		return nil //nolint:nilerr // The memory only saves calls. Nothing rests on it.
	}
	if left.Left*kept <= left.Limit {
		return refuse("This key has %d of its %d calls left in this hour, and those are kept for what an administrator allows. "+
			"Try again later in the hour.", left.Left, left.Limit)
	}
	return nil
}

// spent remembers how many calls are left, for [api.spare].
func (a *api) spent(ctx context.Context) {
	if left := a.left.Load(); left != nil {
		a.remember(ctx, "calls/"+a.key, left)
	}
}

// remember keeps value for later runs. What can't be kept is read again.
func (a *api) remember(ctx context.Context, key string, value any) {
	if err := a.run.Remember(ctx, key, value); err != nil {
		a.run.Log().DebugContext(ctx, "not remembered", "key", key, "why", err)
	}
}

// app is one of the team's.
type app struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Bundle string `json:"bundle,omitempty"`
	SKU    string `json:"sku,omitempty"`
}

func (a app) String() string {
	if a.Name == "" {
		return "the app " + a.ID
	}
	return a.Name + " (" + a.ID + ")"
}

// pages is how many pages of the team's apps are read: 8,000 apps.
const pages = 40

// apps is every app of the key's team.
func (a *api) apps(ctx context.Context) ([]app, error) {
	var all []app
	query := url.Values{"limit": {strconv.Itoa(apple.Page)}, "fields[apps]": {"name,bundleId,sku"}, "sort": {"name"}}
	for range pages {
		var page struct {
			Data []struct {
				ID         string `json:"id"`
				Attributes struct {
					Name     string `json:"name"`
					BundleID string `json:"bundleId"`
					SKU      string `json:"sku"`
				} `json:"attributes"`
			} `json:"data"`
			Links next `json:"links"`
		}
		if err := a.get(ctx, "/v1/apps", query, &page); err != nil {
			return nil, err
		}
		for _, d := range page.Data {
			all = append(all, app{ID: d.ID, Name: inLine(d.Attributes.Name, 60), Bundle: d.Attributes.BundleID, SKU: d.Attributes.SKU})
		}
		cursor := page.Links.cursor()
		if cursor == "" {
			break
		}
		query.Set("cursor", cursor)
	}
	return all, nil
}

// next is a page's link to the one after it.
type next struct {
	Next string `json:"next"`
}

func (n next) cursor() string {
	u, err := url.Parse(n.Next)
	if err != nil {
		return ""
	}
	return u.Query().Get("cursor")
}

// inLine is text in one line of at most n characters.
func inLine(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return text
}
