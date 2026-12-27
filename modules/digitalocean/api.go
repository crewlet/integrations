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
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	base       = "https://api.digitalocean.com"
	tokensPage = "https://cloud.digitalocean.com/account/api/tokens"
	newToken   = tokensPage + "/new"
)

// api is DigitalOcean's API, its requests signed as one of the definition's auths.
type api struct{ http *http.Client }

// fault is an answer of DigitalOcean's that is not the one asked for.
type fault struct {
	outcome module.Outcome
	status  int
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("DigitalOcean answered with the status %d (%s): %s", f.status, f.outcome, cmp.Or(f.said, "it gave no reason"))
}

// came is whether err is an answer of DigitalOcean's that came to one of these.
func came(err error, outcomes ...module.Outcome) bool {
	f, ok := errors.AsType[*fault](err)
	return ok && slices.Contains(outcomes, f.outcome)
}

func (a api) send(ctx context.Context, method, path, body string) (*http.Response, error) {
	var sent io.Reader
	if body != "" {
		sent = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, sent)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return a.http.Do(req)
}

// get decodes what is at path into out.
func (a api) get(ctx context.Context, path string, out any) error {
	resp, err := a.send(ctx, http.MethodGet, path, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		var why struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&why) // one that says nothing is still a no
		return &fault{outcome: outcome, status: resp.StatusCode, said: why.Message}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("reading DigitalOcean's answer to GET %s: %w", path, err)
	}
	return nil
}

// The most rows a page of a listing has, apps aside, and the most pages that are read.
const (
	aPage     = 100
	appsAPage = 20
	maxPages  = 100
)

// list is every row of a listing, which its answer has under key.
//
// ONE THAT DOES NOT END FAILS WHOLE: a listing cut short would take what it did not reach
// off the atlas.
func list[T any](ctx context.Context, a api, path, key string, query url.Values, rows int) ([]T, error) {
	var all []T
	q := url.Values{"per_page": {strconv.Itoa(rows)}}
	for name, values := range query {
		q[name] = values
	}
	for page := 1; page <= maxPages; page++ {
		q.Set("page", strconv.Itoa(page))
		var answer map[string]json.RawMessage
		if err := a.get(ctx, path+"?"+q.Encode(), &answer); err != nil {
			return nil, err
		}
		var got []T
		var links struct {
			Pages struct {
				Next string `json:"next"`
			} `json:"pages"`
		}
		for name, into := range map[string]any{key: &got, "links": &links} {
			if there, ok := answer[name]; ok {
				if err := json.Unmarshal(there, into); err != nil {
					return nil, fmt.Errorf("reading %s in DigitalOcean's answer to GET %s: %w", name, path, err)
				}
			}
		}
		if all = append(all, got...); links.Pages.Next == "" {
			return all, nil
		}
	}
	return nil, fmt.Errorf("the list %s at DigitalOcean does not end within %d pages", path, maxPages)
}

// owner is who a token acts as, and in which team.
type owner struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	Status string `json:"status"`
	Team   team   `json:"team"`
}

func (o owner) String() string {
	who := cmp.Or(o.Name, o.Email, o.UUID)
	if o.Team.Name == "" {
		return who
	}
	return who + " in " + o.Team.Name
}

type team struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

// is is whether the team is the one that a person named, by its name or its Team ID.
func (t team) is(named string) bool {
	named = strings.TrimSpace(named)
	return named != "" && (strings.TrimSpace(t.Name) == named || strings.EqualFold(t.UUID, named))
}

// flaw is why a token can't be worked with, and what a person does about it.
type flaw struct {
	kind         module.Kind // as the company's look finds it
	said, remedy string
}

func (f *flaw) Error() string { return f.said }

func (f *flaw) refusal() *module.Refused {
	return &module.Refused{Said: f.said, Remedy: f.remedy, URL: newToken}
}

// ownerOf is who the token acts as, where that is somebody in the team named. The error is a
// [*flaw] where a person has to do something about the token.
func (a api) ownerOf(ctx context.Context, named string) (owner, error) {
	var got struct {
		Account owner `json:"account"`
	}
	err := a.get(ctx, "/v2/account", &got)
	o := got.Account
	switch {
	case came(err, module.OutcomeForbidden):
		return o, &flaw{module.GrantShort, "This token lacks account:read, which says whose it is.", remake("account:read among them")}
	case err != nil:
		return o, err
	case o.UUID == "":
		return o, errors.New("DigitalOcean's answer to GET /v2/account names nobody")
	case o.Status == "locked":
		return o, &flaw{module.CoveragePartial, "DigitalOcean has locked the account of " + o.String() + ".", "Have it unlocked at DigitalOcean"}
	case o.Team.is(named):
		return o, nil
	}
	return o, &flaw{module.CoveragePartial, "This token was made in " + cmp.Or(o.Team.Name, "no team") + ", and Crewlet is connected to " + named + ".",
		"Switch to " + named + " in the control panel's team menu, make the token there, and delete this one"}
}

// remake is what to do about a token's scopes, which nobody can change.
func remake(with string) string {
	return "Delete this token at DigitalOcean, and make another one with the scopes that the steps name, " + with
}
