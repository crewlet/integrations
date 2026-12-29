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
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	base = "https://api.scaleway.com"
	iam  = "/iam/v1alpha1"

	console          = "https://console.scaleway.com/"
	applicationsPage = console + "iam/applications"
	policiesPage     = console + "iam/policies"
	keysPage         = console + "iam/api-keys"
	organizationPage = console + "organization/settings"
	securityPage     = console + "settings/organization/security"
	quotasPage       = console + "organization/quotas"
)

// api is one Organization at Scaleway, read and changed with the company's key.
type api struct {
	http *http.Client
	org  string

	// stored signs a request to Object Storage for one project, the only one it then answers for.
	stored func(project string) *http.Client
}

func apiOf(run *module.Run, q module.Question) api {
	return api{http: run.HTTP("company"), org: q.Company.Text("organization_id"), stored: func(project string) *http.Client {
		return run.HTTPFor("buckets", map[string]string{"project": project})
	}}
}

// fault is an answer of Scaleway's that is not the one asked for.
type fault struct {
	outcome module.Outcome
	status  int
	kind    string // Scaleway's word for it, such as quotas_exceeded
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("Scaleway answered with the status %d (%s): %s", f.status, f.outcome, cmp.Or(f.said, f.kind, "it gave no reason"))
}

// came is whether err is an answer of Scaleway's that came to one of these.
func came(err error, outcomes ...module.Outcome) bool {
	f, ok := errors.AsType[*fault](err)
	return ok && slices.Contains(outcomes, f.outcome)
}

// do sends one request and decodes the answer into out, where there is one to read.
func (a api) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var sent io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		sent = bytes.NewReader(b)
	}
	address := base + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, address, sent)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		var why struct {
			Type    string          `json:"type"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&why) // one that says nothing is still a no
		f := &fault{outcome: outcome, status: resp.StatusCode, kind: why.Type, said: why.Message}
		if d := string(why.Details); d != "" && d != "null" && d != "[]" {
			f.said = strings.TrimSpace(f.said + " " + d) // the message alone is often "invalid argument(s)"
		}
		return f
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("reading Scaleway's answer to %s %s: %w", method, path, err)
	}
	return nil
}

// The most rows a page of a listing has, and the most pages that are read.
const (
	aPage    = 100
	maxPages = 100
)

// list is every row of a listing, which its answer has under key.
//
// ONE THAT DOES NOT END FAILS WHOLE: a listing cut short would take what it did not reach
// off the atlas, and leave a key alive that was to be deleted.
func list[T any](ctx context.Context, a api, path, key string, query url.Values) ([]T, error) {
	var all []T
	q := url.Values{"page_size": {strconv.Itoa(aPage)}}
	for name, values := range query {
		q[name] = values
	}
	for page := 1; page <= maxPages; page++ {
		q.Set("page", strconv.Itoa(page))
		var answer map[string]json.RawMessage
		if err := a.do(ctx, http.MethodGet, path, q, nil, &answer); err != nil {
			return nil, err
		}
		var got []T
		var total int
		for name, into := range map[string]any{key: &got, "total_count": &total} {
			if there, ok := answer[name]; ok {
				if err := json.Unmarshal(there, into); err != nil {
					return nil, fmt.Errorf("reading %s in Scaleway's answer to GET %s: %w", name, path, err)
				}
			}
		}
		if all = append(all, got...); len(got) == 0 || len(all) >= total {
			return all, nil
		}
	}
	return nil, unending(path, len(all))
}

// unending is the error of a list that has more than the rows read.
func unending(path string, read int) error {
	return fmt.Errorf("the list %s at Scaleway does not end within %d pages: %w", path, maxPages, module.TooMany(read))
}

// ours is the filter for what is this Organization's, with more beside it.
func (a api) ours(more ...string) url.Values {
	q := url.Values{"organization_id": {a.org}}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	return q
}

type application struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Organization string    `json:"organization_id"`
	Made         time.Time `json:"created_at,omitzero"`
}

func (a api) applications(ctx context.Context) ([]application, error) {
	return list[application](ctx, a, iam+"/applications", "applications", a.ours())
}

// application is the one of that id, and false where Scaleway has none.
func (a api) application(ctx context.Context, id string) (application, bool, error) {
	var app application
	err := a.do(ctx, http.MethodGet, iam+"/applications/"+url.PathEscape(id), nil, nil, &app)
	if came(err, module.OutcomeGone) {
		return application{}, false, nil
	}
	return app, err == nil, err
}

type policy struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Application string    `json:"application_id"`
	Made        time.Time `json:"created_at,omitzero"`
}

// policies are those of one application, and with none named every one of the Organization's.
func (a api) policies(ctx context.Context, application string) ([]policy, error) {
	q := a.ours()
	if application != "" {
		q.Set("application_ids", application)
	}
	all, err := list[policy](ctx, a, iam+"/policies", "policies", q)
	if application != "" {
		all = slices.DeleteFunc(all, func(p policy) bool { return p.Application != application })
	}
	return all, err
}

// rule is one of a policy's: permission sets, and the projects or the Organization that they
// hold in.
type rule struct {
	Sets         []string `json:"permission_set_names"`
	Projects     []string `json:"project_ids,omitempty"`
	Organization string   `json:"organization_id,omitempty"`
	Condition    string   `json:"condition,omitempty"`
}

func (a api) rules(ctx context.Context, policy string) ([]rule, error) {
	return list[rule](ctx, a, iam+"/rules", "rules", url.Values{"policy_id": {policy}})
}

// apiKey is one API key. Its secret is never here: the engine keeps it.
type apiKey struct {
	Access      string    `json:"access_key"`
	Application string    `json:"application_id"`
	Description string    `json:"description"`
	Project     string    `json:"default_project_id"`
	Made        time.Time `json:"created_at,omitzero"`
	Ends        time.Time `json:"expires_at,omitzero"`
}

// keys are those of one application, and with none named every one of the Organization's.
func (a api) keys(ctx context.Context, application string) ([]apiKey, error) {
	q := a.ours()
	if application != "" {
		q = a.ours("bearer_id", application, "bearer_type", "application")
	}
	all, err := list[apiKey](ctx, a, iam+"/api-keys", "api_keys", q)
	if application != "" {
		all = slices.DeleteFunc(all, func(k apiKey) bool { return k.Application != application })
	}
	return all, err
}

// set is one permission set that a policy can give.
type set struct {
	Name       string   `json:"name"`
	Scope      string   `json:"scope_type"`
	Categories []string `json:"categories"`
}

func (a api) sets(ctx context.Context) ([]set, error) {
	return list[set](ctx, a, iam+"/permission-sets", "permission_sets", a.ours())
}

type project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a api) projects(ctx context.Context) ([]project, error) {
	return list[project](ctx, a, "/account/v3/projects", "projects", a.ours())
}

// remove deletes what is at path. What is gone already is what was asked for.
func (a api) remove(ctx context.Context, what, id string) error {
	err := a.do(ctx, http.MethodDelete, iam+"/"+what+"/"+url.PathEscape(id), nil, nil, nil)
	if came(err, module.OutcomeGone) {
		return nil
	}
	return err
}
