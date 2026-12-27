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
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

// api is the API of the company's GitLab, its requests signed as one of the definition's
// auths.
type api struct {
	http *http.Client
	web  string // the address of its pages, without a slash at the end
}

// asCompany is the API as whoever made the company's token.
func asCompany(run *module.Run, q module.Question) api {
	return api{http: run.HTTP("company"), web: strings.TrimRight(q.Company.Text("url"), "/")}
}

// asAgent is the API as the account of the agent that a question is about.
func asAgent(run *module.Run, q module.CodeQuestion) api {
	return api{http: run.HTTP("agent"), web: strings.TrimRight(q.Company.Text("url"), "/")}
}

// fault is an answer of GitLab's that is not the one asked for.
type fault struct {
	what    string
	status  int
	outcome module.Outcome
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("GitLab answered %s with %d: %s", f.what, f.status, cmp.Or(f.said, "it gave no reason"))
}

// reason is what GitLab said, as the end of a sentence, and a full stop where it said
// nothing.
func (f *fault) reason() string {
	if said := strings.TrimRight(f.said, ". "); said != "" {
		return ": " + said + "."
	}
	return "."
}

// faultOf is err as an answer of GitLab's that came to one of these, and nil for anything
// else.
func faultOf(err error, outcomes ...module.Outcome) *fault {
	if f, ok := errors.AsType[*fault](err); ok && slices.Contains(outcomes, f.outcome) {
		return f
	}
	return nil
}

func gone(err error) bool { return faultOf(err, module.OutcomeGone) != nil }

// call sends one request and decodes its answer into out, which may be nil.
func (gl api) call(ctx context.Context, method, path string, body, out any) error {
	_, err := gl.told(ctx, method, path, body, out)
	return err
}

// told is call, and what stands above the answer.
func (gl api) told(ctx context.Context, method, path string, body, out any) (http.Header, error) {
	resp, err := gl.send(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if out == nil {
		return resp.Header, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return nil, fmt.Errorf("reading GitLab's answer to %s: %w", named(method, path), err)
	}
	return resp.Header, nil
}

// send sends one request, and is its answer where that is a yes. The caller closes it.
func (gl api) send(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var sent []byte
	if body != nil {
		var err error
		if sent, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, gl.web+"/api/v4"+path, bytes.NewReader(sent))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := gl.http.Do(req)
	if err != nil {
		return nil, err
	}
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		defer resp.Body.Close()
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return nil, &fault{what: named(method, path), status: resp.StatusCode, outcome: outcome, said: reasonIn(text)}
	}
	return resp, nil
}

// named is a request without its query.
func named(method, path string) string {
	route, _, _ := strings.Cut(path, "?")
	return method + " " + route
}

func (gl api) get(ctx context.Context, path string, out any) error {
	return gl.call(ctx, http.MethodGet, path, nil, out)
}

// reasonIn is why GitLab said no. Its `message` is a text, a list, or the texts of each
// field that is wrong. A gateway's page is no reason, so what can't be read says nothing.
func reasonIn(text []byte) string {
	var refusal struct {
		Message     any    `json:"message"`
		Description string `json:"error_description"`
		Error       any    `json:"error"`
	}
	if json.Unmarshal(text, &refusal) != nil {
		return ""
	}
	return cmp.Or(words(refusal.Message), refusal.Description, words(refusal.Error))
}

func words(v any) string {
	var all []string
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		for _, one := range v {
			all = append(all, words(one))
		}
	case map[string]any:
		for field, one := range v {
			said := words(one)
			if field != "base" {
				said = field + " " + said
			}
			all = append(all, said)
		}
		slices.Sort(all)
	}
	return strings.Join(slices.DeleteFunc(all, func(s string) bool { return s == "" }), "; ")
}

// The bounds of a listing: 100 rows a page, which is the most GitLab gives for one, and
// 5,000 rows in all.
const (
	rowsAPage = 100
	maxPages  = 50
)

// list reads a listing to its end, which is the first page that is not full.
//
// A LISTING THAT DID NOT END FAILS: one cut short would say of an account, a token or a
// webhook that there is none. The page after the last is asked for, since a listing may
// end exactly there.
func list[T any](ctx context.Context, gl api, path string) ([]T, error) {
	var all []T
	sign := "?"
	if strings.Contains(path, "?") {
		sign = "&"
	}
	for page := 1; page <= maxPages+1; page++ {
		var rows []T
		if err := gl.get(ctx, fmt.Sprintf("%s%sper_page=%d&page=%d", path, sign, rowsAPage, page), &rows); err != nil {
			return nil, err
		}
		if page > maxPages && len(rows) > 0 {
			break
		}
		if all = append(all, rows...); len(rows) < rowsAPage {
			return all, nil
		}
	}
	return nil, module.TooMany(maxPages * rowsAPage)
}

// sideBySide is how many requests go out at once: GitLab.com counts them by the minute,
// and a small instance of one's own has few workers.
const sideBySide = 8

// each does the same for every one of all, several side by side, and is the first error
// in their order.
func each[T any](all []T, do func(int, T) error) error {
	errs := make([]error, len(all))
	slots := make(chan struct{}, sideBySide)
	var done sync.WaitGroup
	for i, one := range all {
		slots <- struct{}{}
		done.Go(func() {
			defer func() { <-slots }()
			errs[i] = do(i, one)
		})
	}
	done.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func number(n int64) string { return strconv.FormatInt(n, 10) }

func groupPath(id int64) string { return "/groups/" + number(id) }

// projectPath is a project by its whole path, or by its id.
func projectPath(project string) string { return "/projects/" + url.PathEscape(project) }
