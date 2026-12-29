package main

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
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const base = "https://api.cloudflare.com/client/v4"

// api is one account at Cloudflare, read and changed with the company's token.
type api struct {
	http    *http.Client
	account string
}

func apiOf(run *module.Run, q module.Question) api {
	return api{http: run.HTTP("company"), account: q.Company.Text("account_id")}
}

// tokensPage is where a person makes and changes the account's API tokens.
func (a api) tokensPage() string {
	return "https://dash.cloudflare.com/" + url.PathEscape(a.account) + "/api-tokens"
}

// fault is an answer of Cloudflare's that is not the one asked for.
type fault struct {
	outcome module.Outcome
	status  int
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("Cloudflare answered with the status %d (%s): %s", f.status, f.outcome, cmp.Or(f.said, "it gave no reason"))
}

// came is whether err is an answer of Cloudflare's that came to one of these.
func came(err error, outcomes ...module.Outcome) bool {
	f, ok := errors.AsType[*fault](err)
	return ok && slices.Contains(outcomes, f.outcome)
}

type message struct {
	Message string    `json:"message"`
	Chain   []message `json:"error_chain"`
}

// words are what the innermost messages say: the outer one is often no more than
// "Authentication error".
func words(of []message) string {
	var all []string
	for _, m := range of {
		if s := cmp.Or(words(m.Chain), m.Message); s != "" && !slices.Contains(all, s) {
			all = append(all, s)
		}
	}
	return strings.Join(all, "; ")
}

type paging struct {
	TotalCount int    `json:"total_count"`
	TotalPages int    `json:"total_pages"`
	Cursor     string `json:"cursor"`
}

// do sends one request and decodes the result into out, where there is one to read.
func (a api) do(ctx context.Context, method, path string, query url.Values, body, out any) (paging, error) {
	var sent io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return paging{}, err
		}
		sent = bytes.NewReader(b)
	}
	address := base + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, address, sent)
	if err != nil {
		return paging{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return paging{}, err
	}
	defer resp.Body.Close()
	var answer struct {
		Errors []message       `json:"errors"`
		Result json.RawMessage `json:"result"`
		Paging paging          `json:"result_info"`
	}
	unread := json.NewDecoder(resp.Body).Decode(&answer)
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		return paging{}, &fault{outcome: outcome, status: resp.StatusCode, said: words(answer.Errors)}
	}
	if unread == nil && out != nil {
		unread = json.Unmarshal(answer.Result, out)
	}
	if unread != nil {
		return paging{}, fmt.Errorf("reading Cloudflare's answer to %s %s: %w", method, path, unread)
	}
	return answer.Paging, nil
}

func (a api) get(ctx context.Context, path string, query url.Values, out any) error {
	_, err := a.do(ctx, http.MethodGet, path, query, nil, out)
	return err
}

// The most rows a page of each listing has, and the most pages that are read.
const (
	aPage        = 50
	recordsAPage = 1000
	pagesAPage   = 10
	maxPages     = 200
)

// list is every row of a listing.
//
// ONE THAT DOES NOT END FAILS WHOLE: a listing cut short would take what it did not
// reach off the atlas, and a zone it did not reach out of an agent's token.
func list[T any](ctx context.Context, a api, path string, query url.Values, rows int) ([]T, error) {
	var all []T
	q := maps.Clone(query)
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", strconv.Itoa(rows))
	for page := 1; page <= maxPages; page++ {
		q.Set("page", strconv.Itoa(page))
		var got []T
		of, err := a.do(ctx, http.MethodGet, path, q, nil, &got)
		if err != nil {
			return nil, err
		}
		all = append(all, got...)
		last := len(got) < rows
		switch {
		case len(got) == 0:
			last = true
		case of.TotalPages > 0:
			last = page >= of.TotalPages
		case of.TotalCount > 0:
			last = len(all) >= of.TotalCount
		}
		if last {
			return all, nil
		}
	}
	return nil, unending(path, len(all))
}

// unending is the error of a list that has more than the rows read.
func unending(path string, read int) error {
	return fmt.Errorf("the list %s at Cloudflare does not end within %d pages: %w", path, maxPages, module.TooMany(read))
}

func (a api) of(path string) string { return "/accounts/" + url.PathEscape(a.account) + path }

// group is one permission a token can be given.
type group struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Scopes     []string `json:"scopes"`
	Selectable *bool    `json:"is_selectable"` // absent is yes
}

func (a api) groups(ctx context.Context) ([]group, error) {
	return list[group](ctx, a, a.of("/tokens/permission_groups"), nil, aPage)
}

type zone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (a api) zones(ctx context.Context) ([]zone, error) {
	return list[zone](ctx, a, "/zones", url.Values{"account.id": {a.account}}, aPage)
}

// zoneKey is a zone's name as two are compared.
func zoneKey(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// token is an account API token. Its value is never here: the engine keeps it.
type token struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Status   string    `json:"status"`
	Made     time.Time `json:"issued_on,omitzero"`
	Ends     time.Time `json:"expires_on,omitzero"`
	Policies []policy  `json:"policies"`
}

const active, disabled = "active", "disabled"

// ended is whether the token is past its end, which it never comes back from.
func (t token) ended(now time.Time) bool {
	return t.Status == "expired" || !t.Ends.IsZero() && !t.Ends.After(now)
}

func (a api) tokenPath(id string) string { return a.of("/tokens/" + url.PathEscape(id)) }

// token is the token of that id, and false where Cloudflare has none.
func (a api) token(ctx context.Context, id string) (token, bool, error) {
	var t token
	err := a.get(ctx, a.tokenPath(id), nil, &t)
	if came(err, module.OutcomeGone) {
		return token{}, false, nil
	}
	return t, err == nil, err
}

// own is the company's token: what it is, and what it may do where Cloudflare shows it
// that. shown is false where it doesn't, which says nothing about what the token holds.
func (a api) own(ctx context.Context) (t token, shown bool, err error) {
	if err = a.get(ctx, a.of("/tokens/verify"), nil, &t); err != nil || t.Status != active {
		return t, false, err
	}
	whole, there, err := a.token(ctx, t.ID)
	if came(err, module.OutcomeForbidden) || err == nil && !there {
		return t, false, nil
	}
	return whole, err == nil, err
}

// written is a token as Cloudflare takes one. Its update replaces the whole of it. It has
// no condition on an address: Cloudflare's MCP server refuses a token with one.
type written struct {
	Name     string    `json:"name"`
	Policies []policy  `json:"policies"`
	Ends     time.Time `json:"expires_on,omitzero"`
	Status   string    `json:"status,omitempty"`
}

func (a api) update(ctx context.Context, t token) error {
	_, err := a.do(ctx, http.MethodPut, a.tokenPath(t.ID), nil,
		written{Name: t.Name, Policies: t.Policies, Ends: t.Ends, Status: t.Status}, nil)
	return err
}

// remove deletes a token. One that is gone already is what was asked for.
func (a api) remove(ctx context.Context, id string) error {
	_, err := a.do(ctx, http.MethodDelete, a.tokenPath(id), nil, nil, nil)
	if came(err, module.OutcomeGone) {
		return nil
	}
	return err
}
