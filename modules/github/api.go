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
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

// api is GitHub, with its requests signed as one of the definition's auths.
type api struct {
	http *http.Client
	base string // https://api.github.com, or where a server of the company's own has it
}

func apiOf(run *module.Run, q module.Question, as string) api {
	return api{http: run.HTTP(as), base: strings.TrimSuffix(q.Company.Text("api"), "/")}
}

// fault is an answer of GitHub's that is not the one asked for.
type fault struct {
	outcome module.Outcome
	status  int
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("GitHub answered with the status %d (%s): %s", f.status, f.outcome, cmp.Or(f.said, "it gave no reason"))
}

// came is whether err is an answer of GitHub's that came to one of these.
func came(err error, outcomes ...module.Outcome) bool {
	f, ok := errors.AsType[*fault](err)
	return ok && slices.Contains(outcomes, f.outcome)
}

// planLacks is whether GitHub refused what the repository's plan does not have, such as
// rules for a private one of a free organization. Only its words tell that from an app
// that lacks a permission.
func planLacks(err error) bool {
	f, ok := errors.AsType[*fault](err)
	said := ""
	if ok && f.outcome == module.OutcomeForbidden {
		said = strings.ToLower(f.said)
	}
	return strings.Contains(said, "upgrade to github") || strings.Contains(said, "make this repository public")
}

// How GitHub writes its answers, and the version of its API that they are in.
const (
	inJSON     = "application/vnd.github+json"
	asItIs     = "application/vnd.github.raw+json" // a file's bytes, and nothing around them
	apiVersion = "2022-11-28"
)

// open sends one request and is GitHub's yes, for the caller to read and to close.
func (a api) open(ctx context.Context, method, path string, query url.Values, body any, accept string) (*http.Response, error) {
	var sent io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		sent = bytes.NewReader(b)
	}
	address := a.base + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, address, sent)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	outcome := module.OutcomeOf(resp)
	if outcome == module.OutcomeYes {
		return resp, nil
	}
	defer resp.Body.Close()
	return nil, &fault{outcome: outcome, status: resp.StatusCode, said: reasons(resp.Body)}
}

// reasons are GitHub's own words for a no. Where it calls something invalid, what is wrong
// with it stands in a list behind that, each as an object or as a mere text.
func reasons(body io.Reader) string {
	var no struct {
		Message string            `json:"message"`
		Errors  []json.RawMessage `json:"errors"`
	}
	_ = json.NewDecoder(body).Decode(&no) // One without JSON has no words worth telling.
	words := []string{no.Message}
	for _, e := range no.Errors {
		var of struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(e, &of) != nil {
			_ = json.Unmarshal(e, &of.Message)
		}
		words = append(words, of.Message)
	}
	return strings.Join(slices.DeleteFunc(words, func(s string) bool { return s == "" }), ": ")
}

// do sends one request and decodes the answer into out, where there is one to read.
func (a api) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	_, err := a.doing(ctx, method, path, query, body, out)
	return err
}

// doing is do, and has the header of the answer too.
func (a api) doing(ctx context.Context, method, path string, query url.Values, body, out any) (http.Header, error) {
	resp, err := a.open(ctx, method, path, query, body, inJSON)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if out == nil {
		return resp.Header, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return nil, fmt.Errorf("reading GitHub's answer to %s %s: %w", method, path, err)
	}
	return resp.Header, nil
}

func (a api) get(ctx context.Context, path string, query url.Values, out any) error {
	return a.do(ctx, http.MethodGet, path, query, nil, out)
}

// aPage is how many rows a page has, which is the most GitHub gives.
const aPage = 100

// page asks for the page of this number.
func page(query url.Values, number int) url.Values {
	q := maps.Clone(query)
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", strconv.Itoa(aPage))
	q.Set("page", strconv.Itoa(number))
	return q
}

// list is every row of a listing, whose pages rows reads.
//
// ONE THAT DOES NOT END WITHIN most PAGES FAILS WHOLE: a review that was not read could be
// the one that asks for changes, and a check the one that failed.
func list[P, R any](ctx context.Context, a api, path string, query url.Values, most int, rows func(P) []R) ([]R, error) {
	var all []R
	for number := 1; ; number++ {
		var got P
		if err := a.get(ctx, path, page(query, number), &got); err != nil {
			return nil, err
		}
		more := rows(got)
		if number > most {
			if len(more) == 0 {
				return all, nil
			}
			return nil, fmt.Errorf("the list %s at GitHub has more than %d rows", path, most*aPage)
		}
		all = append(all, more...)
		if len(more) < aPage {
			return all, nil
		}
	}
}

// itself is how a listing's page is read that is nothing but its rows.
func itself[R any](page []R) []R { return page }

// together does these side by side, and is what went wrong with any of them.
func together(all ...func() error) error {
	errs := make([]error, len(all))
	var running sync.WaitGroup
	for i, do := range all {
		running.Go(func() { errs[i] = do() })
	}
	running.Wait()
	return errors.Join(errs...)
}

// refPath is a name with slashes in it, such as a branch's, as a path has it.
func refPath(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}
