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
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

// api is one of Atlassian's, its requests signed as one of the definition's auths.
type api struct {
	http *http.Client
	name string // what a person calls it, such as Jira
	root string // its address, without a slash at the end
}

// fault is an answer of Atlassian's that is not the one asked for.
type fault struct {
	name, what string
	status     int
	outcome    module.Outcome
	said       string
}

func (f *fault) Error() string {
	return fmt.Sprintf("%s answered %s with %d: %s", f.name, f.what, f.status, cmp.Or(f.said, "it gave no reason"))
}

// reason is what was said, as the end of a sentence, and a full stop where nothing was.
func (f *fault) reason() string {
	if said := strings.TrimRight(f.said, ". "); said != "" {
		return ": " + said + "."
	}
	return "."
}

// faultOf is err as an answer that came to one of these, and nil for anything else.
func faultOf(err error, outcomes ...module.Outcome) *fault {
	if f, ok := errors.AsType[*fault](err); ok && slices.Contains(outcomes, f.outcome) {
		return f
	}
	return nil
}

func gone(err error) bool { return faultOf(err, module.OutcomeGone) != nil }

// denied is err as a no that somebody has to do something about, and nil for anything else.
func denied(err error) *fault {
	return faultOf(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone, module.OutcomeWrong)
}

// send sends one request, and gives back what came of it, for the caller to close.
func (a api) send(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var sent []byte
	if body != nil {
		var err error
		if sent, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, a.root+path, bytes.NewReader(sent))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		defer resp.Body.Close()
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return nil, &fault{name: a.name, what: asked(method, path), status: resp.StatusCode, outcome: outcome, said: reasonIn(text)}
	}
	return resp, nil
}

// asked is a request in an error. What follows its address may be somebody's words.
func asked(method, path string) string {
	route, _, _ := strings.Cut(path, "?")
	return method + " " + route
}

// call sends one request and decodes its answer into out, which may be nil. An answer
// without a body leaves out as it is: Atlassian answers several writes with none.
func (a api) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := a.send(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("reading %s's answer to %s: %w", a.name, asked(method, path), err)
	}
	return nil
}

func (a api) get(ctx context.Context, path string, out any) error {
	return a.call(ctx, http.MethodGet, path, nil, out)
}

// reasonIn is why Atlassian said no. Jira has `errorMessages` and `errors` by the field's
// name, Confluence `message` or `errors` with a title each, and the organization's API one
// or the other. A gateway's page is no reason, so what can't be read says nothing.
func reasonIn(text []byte) string {
	var no struct {
		Messages []string `json:"errorMessages"`
		Message  string   `json:"message"`
		Errors   any      `json:"errors"`
	}
	if json.Unmarshal(text, &no) != nil {
		return ""
	}
	all := slices.Concat(no.Messages, []string{no.Message})
	switch errs := no.Errors.(type) {
	case map[string]any:
		var fields []string
		for field, said := range errs {
			fields = append(fields, fmt.Sprintf("%s: %v", field, said))
		}
		slices.Sort(fields)
		all = append(all, fields...)
	case []any:
		for _, one := range errs {
			if e, ok := one.(map[string]any); ok {
				title, _ := e["title"].(string)
				detail, _ := e["detail"].(string)
				message, _ := e["message"].(string)
				all = append(all, cmp.Or(detail, title, message))
			}
		}
	}
	return strings.Join(slices.DeleteFunc(all, func(s string) bool { return strings.TrimSpace(s) == "" }), "; ")
}

// maxPages is how many pages of a listing are read. Each has 80 rows or more.
const maxPages = 50

// pages reads a listing to its end. page asks for the one at a cursor, the first with an
// empty one, and gives back its rows and the next cursor.
//
// A LISTING THAT DID NOT END FAILS: one cut short would say of an account or a webhook that
// there is none, and a second one would be made.
func pages[T any](page func(cursor string) (rows []T, next string, err error)) ([]T, error) {
	var all []T
	cursor := ""
	for range maxPages {
		rows, next, err := page(cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if next == "" {
			return all, nil
		}
		if next == cursor {
			return nil, errors.New("a listing of Atlassian's gave the page it was asked for as the next one")
		}
		cursor = next
	}
	return nil, module.TooMany(len(all))
}

// cursorIn is the cursor of a listing's link to its next page: the link is the cursor
// itself, or an address that has it. ONE THAT IS NEITHER IS AN ERROR, since the listing
// would seem to end there.
func cursorIn(next string) (string, error) {
	next = strings.TrimSpace(next)
	if !strings.ContainsAny(next, "/?") {
		return next, nil
	}
	link, err := url.Parse(next)
	if err != nil || link.Query().Get("cursor") == "" {
		return "", errors.New("the link to a listing's next page has no cursor")
	}
	return link.Query().Get("cursor"), nil
}

// sideBySide is how many requests go out at once.
const sideBySide = 6

// each does the same for every one of all, several side by side, and is the first error in
// their order.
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

// few are the first of these names, and how many more there are.
func few(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
}
