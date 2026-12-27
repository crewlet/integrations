package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// api is the API of the organization's region, its requests signed as one of the
// definition's auths.
type api struct {
	http *http.Client
	site string
}

// asCompany is the API as the user whose application key the company gave.
func asCompany(run *module.Run, q module.Question) api {
	return api{http: run.HTTP("company"), site: q.Company.Text("site")}
}

// page is an address of the organization's settings at Datadog. The definition has the
// host of each region's web pages.
func page(q module.Question, name string) string {
	return "https://" + q.Company.Text("site.app") + "/organization-settings/" + name
}

// fault is an answer of Datadog's that is not the one asked for.
type fault struct {
	what    string
	status  int
	outcome module.Outcome
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("Datadog answered %s with %d: %s", f.what, f.status, cmp.Or(f.said, "it gave no reason"))
}

// reason is what Datadog said, as the end of a sentence, and a full stop where it said
// nothing.
func (f *fault) reason() string {
	if said := strings.TrimRight(f.said, ". "); said != "" {
		return ": " + said + "."
	}
	return "."
}

// faultOf is err as an answer of Datadog's that came to one of these, and nil for
// anything else.
func faultOf(err error, outcomes ...module.Outcome) *fault {
	if f, ok := errors.AsType[*fault](err); ok {
		for _, o := range outcomes {
			if f.outcome == o {
				return f
			}
		}
	}
	return nil
}

func gone(err error) bool { return faultOf(err, module.OutcomeGone) != nil }

func forbidden(err error) bool { return faultOf(err, module.OutcomeForbidden) != nil }

// call sends one request and decodes its answer into out, which may be nil.
func (dd api) call(ctx context.Context, method, path string, body, out any) error {
	var sent []byte
	if body != nil {
		var err error
		if sent, err = json.Marshal(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api."+dd.site+path, bytes.NewReader(sent))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := dd.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	route, _, _ := strings.Cut(path, "?")
	what := method + " " + route
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		f := &fault{what: what, status: resp.StatusCode, outcome: outcome}
		// A gateway's page is no reason, so what can't be read says nothing.
		var refusal struct {
			Errors []json.RawMessage `json:"errors"`
		}
		if json.NewDecoder(resp.Body).Decode(&refusal) == nil {
			f.said = reasons(refusal.Errors)
		}
		return f
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("reading Datadog's answer to %s: %w", what, err)
	}
	return nil
}

func (dd api) get(ctx context.Context, path string, out any) error {
	return dd.call(ctx, http.MethodGet, path, nil, out)
}

// reasons are an answer's errors as one text. Most of Datadog's routes give texts, and
// some an object with the detail.
func reasons(all []json.RawMessage) string {
	var said []string
	for _, one := range all {
		var text string
		if json.Unmarshal(one, &text) != nil {
			var object struct {
				Title  string `json:"title"`
				Detail string `json:"detail"`
			}
			if json.Unmarshal(one, &object) == nil {
				text = cmp.Or(object.Detail, object.Title)
			}
		}
		if text = strings.TrimSpace(text); text != "" {
			said = append(said, text)
		}
	}
	return strings.Join(said, "; ")
}

// The bounds of a listing: 100 rows a page, which is the most Datadog gives for one, and
// 20,000 rows in all.
const (
	rowsAPage = 100
	maxPages  = 200
)

// eachPage reads a listing to its end, which is the first page that is not full.
//
// A LISTING THAT DID NOT END FAILS: one cut short would say of an account that it is
// gone, and take what it did not reach off the atlas. The page after the last is asked
// for, since a listing may end exactly there.
func eachPage(read func(page int) (rows int, err error)) error {
	for page := range maxPages + 1 {
		rows, err := read(page)
		if err != nil {
			return err
		}
		if page == maxPages && rows > 0 {
			break
		}
		if rows < rowsAPage {
			return nil
		}
	}
	return module.TooMany(maxPages * rowsAPage)
}

// paged is one page of a listing of the newer API, whose first page is 0.
func paged(path string, page int) string {
	return fmt.Sprintf("%s?page[size]=%d&page[number]=%d", path, rowsAPage, page)
}
