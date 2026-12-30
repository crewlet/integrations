package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Each agent's app brings what happens in the repositories that it is installed on. For all
// others too the company asks for the whole organization, whose webhook takes the token of
// one of its owners. That token does nothing else.

// everywhere is the answer to `coverage` that asks for it.
const everywhere = "organization"

// owner is GitHub with the company's own token.
type owner struct {
	api
	org  string
	page string // where a person sees the organization's webhooks
}

func ownerOf(run *module.Run, q module.Question) owner {
	org := q.Company.Text("org")
	return owner{api: apiOf(run, q, "company"), org: org, page: settingsAt(q, "hooks")}
}

// pageAt is a page of GitHub's for a person. The engine draws no link to one without https,
// which a company's own server may lack.
func pageAt(q module.Question, path string) string {
	return strings.TrimSuffix(q.Company.Text("url"), "/") + path
}

// organizations is where a person sees the names of those that they are in, and makes one.
func organizations(q module.Question) string { return pageAt(q, "/settings/organizations") }

func (o owner) itself() string { return "/orgs/" + url.PathEscape(o.org) }

func (o owner) hooks() string { return o.itself() + "/hooks" }

func (o owner) hook(id int64) string { return o.hooks() + "/" + strconv.FormatInt(id, 10) }

// no is err as a person is to hear it, where it is theirs to see to.
func (o owner) no(err error) error {
	f, ok := errors.AsType[*fault](err)
	if !ok {
		return err
	}
	const scope = "the scope admin:org_hook, or with read and write access to its webhooks"
	switch f.outcome {
	case module.OutcomeRefused:
		return &module.Refused{Said: said("GitHub does not accept the organization token", f), Remedy: "Make a new token and enter it here"}
	case module.OutcomeGone:
		// What GitHub says of a token that lacks the scope too.
		return &module.Refused{Said: "GitHub does not show the organization token the webhooks of " + o.org + ".",
			Remedy: "Use a token of an owner of " + o.org + " with " + scope}
	case module.OutcomeForbidden:
		return &module.Refused{Said: said("GitHub refuses the organization token the webhooks of "+o.org, f),
			Remedy: "Use a token of an owner of " + o.org + " with " + scope}
	case module.OutcomeWrong:
		return &module.Refused{Said: said("GitHub does not take the webhook of "+o.org, f), URL: o.page}
	}
	return err
}

// companysToken is whether the organization's token does what it is for. Without one only the
// organization's name can be wrong.
func companysToken(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	var none, answer module.CompanyAnswer
	if q.Company.Text("coverage") != everywhere {
		return named(ctx, run, q)
	}
	o := ownerOf(run, q.Question)
	resp, err := o.open(ctx, http.MethodGet, o.hooks(), url.Values{"per_page": {"1"}}, nil, inJSON)
	if came(err, module.OutcomeGone) && came(o.get(ctx, o.itself(), nil, nil), module.OutcomeGone) {
		return none, &module.Refused{Said: "GitHub has no organization called " + o.org + ".",
			Remedy: "Enter the name that its address on GitHub ends with", URL: organizations(q.Question)}
	}
	if err != nil {
		return none, o.no(err)
	}
	defer resp.Body.Close()
	answer.Ends = endOf(resp.Header)
	var who account
	switch err := o.get(ctx, "/user", nil, &who); {
	case err == nil:
		answer.Facts = []module.Fact{{Label: "Signs in as", Value: who.Login}}
	case !came(err, module.OutcomeForbidden, module.OutcomeGone): // It is no person's token.
		return none, o.no(err)
	}
	return answer, nil
}

// public is github.com's API, which tells anybody whether there is an organization. A server of
// the company's own may ask who wants to know.
const public = "https://api.github.com"

// named is whether GitHub has the organization, for a company that gave no token. A wrong name
// showed only with the first agent's app before, as a page that GitHub does not have.
//
// ONLY A PERSON'S TEST ASKS. GitHub answers 60 such requests an hour for all who share an
// address, and to make an agent's app takes one of them. So where it does not say, the test
// says that. A name that GitHub doesn't show is no refusal, since it hides some accounts from
// strangers: only a person's account is one.
func named(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	o := owner{api: apiOf(run, q.Question, module.Nobody), org: q.Company.Text("org")}
	if !q.Test || o.base != public {
		return module.CompanyAnswer{}, nil
	}
	is := func(value string) (module.CompanyAnswer, error) {
		return module.CompanyAnswer{Facts: []module.Fact{{Label: "Organization", Value: value}}}, nil
	}
	var there struct{ Login, Name string }
	switch err := o.get(ctx, o.itself(), nil, &there); {
	case err == nil:
		return is(cmp.Or(there.Name, there.Login))
	case !came(err, module.OutcomeGone):
		return is("Not checked, because GitHub did not say")
	}
	if o.get(ctx, "/users/"+url.PathEscape(o.org), nil, nil) == nil {
		return module.CompanyAnswer{}, &module.Refused{Said: o.org + " is a person's account at GitHub, and no organization.",
			Remedy: "Enter an organization, which a person can create at GitHub", URL: organizations(q.Question)}
	}
	return module.CompanyAnswer{Found: []module.Found{{
		Kind: module.GrantShort, Title: "Organization not found", About: "org",
		Said:   "GitHub shows no organization called " + o.org + ".",
		Remedy: "Enter the name that its address on GitHub ends with. If GitHub hides it from strangers, connect it all the same",
		URL:    organizations(q.Question),
	}}}, nil
}

// endOf is when the token that GitHub answered stops working, and zero where it says none.
func endOf(answered http.Header) time.Time {
	said := answered.Get("GitHub-Authentication-Token-Expiration")
	for _, form := range []string{"2006-01-02 15:04:05 MST", "2006-01-02 15:04:05 -0700"} {
		if t, err := time.Parse(form, said); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// hookEvents are what the definition's events read, by the alphabet. A busy organization's
// pushes alone would be thousands of deliveries that wake nobody.
var hookEvents = []string{
	"issue_comment", "issues", "pull_request", "pull_request_review", "pull_request_review_comment", "workflow_run",
}

// hook is a webhook as GitHub keeps it. It never shows the secret.
type hook struct {
	ID     int64    `json:"id,omitempty"`
	Name   string   `json:"name"` // "web" of all of them
	Active bool     `json:"active"`
	Events []string `json:"events"`
	Config leads    `json:"config"`
}

// leads is where a webhook leads, and how it sends. The organization's has this, and an app's.
type leads struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	InsecureSSL any    `json:"insecure_ssl"` // "0" or 0 where it looks at certificates
	Secret      string `json:"secret,omitempty"`
}

// leadsTo is that as it has to be, signing with the secret at this place. IT IS ALWAYS SENT
// WHOLE: GitHub puts these settings in the place of those there are, and a webhook that lost
// its secret would sign nothing.
func leadsTo(address, secret string) leads {
	return leads{URL: address, ContentType: "json", InsecureSSL: "0", Secret: module.Secret(secret)}
}

// unlike is what there has that l has not.
func (l leads) unlike(there leads) (has []string) {
	if there.URL != l.URL {
		has = append(has, "another address")
	}
	if there.ContentType != l.ContentType {
		has = append(has, "another format")
	}
	if fmt.Sprint(there.InsecureSSL) != l.InsecureSSL {
		has = append(has, "its certificate check off")
	}
	return has
}

// hookAt is the organization's webhook as it has to be.
func hookAt(address string) hook {
	return hook{Name: "web", Active: true, Events: hookEvents, Config: leadsTo(address, "company.webhook_secret")}
}

// unlike is what there has that h has not.
func (h hook) unlike(there hook) []string {
	has := h.Config.unlike(there.Config)
	if !slices.Equal(slices.Compact(slices.Sorted(slices.Values(there.Events))), h.Events) {
		has = append(has, "other events")
	}
	if !there.Active {
		has = append(has, "been switched off")
	}
	return has
}

// registered is the webhook that is on record: its number, and the fingerprint of the secret
// that GitHub was told. For one that is looked after no longer, the day until which
// [leftBehind] says so stands in place of the fingerprint.
func registered(q module.Question) (id int64, with string) {
	number, with, _ := strings.Cut(q.Company.Text("registered"), " ")
	id, _ = strconv.ParseInt(number, 10, 64)
	return id, with
}

// record is what an answer keeps so that [registered] reads it again, and nothing where it
// is on record already.
func record(q module.Question, id int64, with string) map[string]string {
	now := strings.TrimSpace(strconv.FormatInt(id, 10) + " " + with)
	if now == q.Company.Text("registered") {
		return nil
	}
	return map[string]string{"registered": now}
}

// webhook keeps the webhook of an agent's app, or the organization's where the company asked
// for that.
func webhook(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
	if q.Agent != nil {
		return appsWebhook(ctx, run, q)
	}
	if q.Company.Text("coverage") != everywhere {
		answer := leftBehind(q)
		if q.Want == module.WantKept && !reached(q) {
			answer.Found = append(answer.Found, outOfReach(q))
		}
		return answer, nil
	}
	o := ownerOf(run, q.Question)
	ours, err := o.ours(ctx, q)
	switch {
	case err != nil:
	case q.Want == module.WantGone:
		err = o.remove(ctx, ours)
	case q.Test:
		return o.look(q, ours), nil
	default:
		var id int64
		if id, err = o.settle(ctx, q, ours); err == nil {
			return module.WebhookAnswer{Keep: record(q.Question, id, q.Fingerprint)}, nil
		}
	}
	return module.WebhookAnswer{}, o.no(err)
}

// ours are the organization's webhooks that are this deployment's: the one on record first,
// which may still have an address from before, and any other that posts here.
func (o owner) ours(ctx context.Context, q module.WebhookQuestion) ([]hook, error) {
	all, err := list(ctx, o.api, o.hooks(), nil, 10, itself[hook])
	if err != nil {
		return nil, err
	}
	recorded, _ := registered(q.Question)
	var first, others []hook
	for _, h := range all {
		switch {
		case h.ID == recorded:
			first = append(first, h)
		case q.Address != "" && h.Config.URL == q.Address:
			others = append(others, h)
		}
	}
	return append(first, others...), nil
}

// current is whether GitHub signs what h sends with today's secret, as far as the record says.
func current(q module.WebhookQuestion, h hook) bool {
	id, with := registered(q.Question)
	return h.ID == id && with == q.Fingerprint
}

// settle leaves one webhook that is as wanted, and gives its number. It writes nothing where
// nothing differs.
func (o owner) settle(ctx context.Context, q module.WebhookQuestion, ours []hook) (int64, error) {
	want := hookAt(q.Address)
	if len(ours) == 0 {
		var made hook
		err := o.do(ctx, http.MethodPost, o.hooks(), nil, want, &made)
		return made.ID, err
	}
	h := ours[0]
	if len(want.unlike(h)) > 0 || !current(q, h) {
		if err := o.do(ctx, http.MethodPatch, o.hook(h.ID), nil, want, nil); err != nil {
			return 0, err
		}
	}
	// Two that post here would send every event twice, one of them under an older secret.
	return h.ID, o.remove(ctx, ours[1:])
}

func (o owner) remove(ctx context.Context, all []hook) error {
	for _, h := range all {
		err := o.do(ctx, http.MethodDelete, o.hook(h.ID), nil, nil, nil)
		if err != nil && !came(err, module.OutcomeGone) {
			return err
		}
	}
	return nil
}

// look is what is not as wanted, for somebody who only wants to know.
func (o owner) look(q module.WebhookQuestion, ours []hook) module.WebhookAnswer {
	found := module.Found{Kind: module.IngressPending, Title: "Webhook not registered yet", About: "coverage", URL: o.page,
		Said: "GitHub has no webhook for " + o.org + " that comes here. Crewlet registers it at the next sync."}
	if len(ours) > 0 {
		differs := hookAt(q.Address).unlike(ours[0])
		if !current(q, ours[0]) {
			differs = append([]string{"another secret"}, differs...)
		}
		if len(differs) == 0 {
			return module.WebhookAnswer{}
		}
		found.Kind, found.Title = module.IngressBlocked, "Webhook changed at GitHub"
		found.Said = "The webhook of " + o.org + " has " + strings.Join(differs, " and ") + ". Crewlet corrects it at the next sync."
	}
	return module.WebhookAnswer{Found: []module.Found{found}}
}

// aNote is how long a person is told of a webhook that was left behind.
const aNote = 30 // days

// leftBehind says of the organization's webhook that it is still there, once the company
// wants it no longer.
//
// CREWLET CAN NEITHER DELETE IT THEN NOR SEE WHETHER SOMEBODY DID: the token was asked for by
// the other answer, and went with it. So the note has a last day, and names it.
func leftBehind(q module.WebhookQuestion) module.WebhookAnswer {
	id, with := registered(q.Question)
	if id == 0 {
		return module.WebhookAnswer{}
	}
	last, err := time.Parse(time.DateOnly, with)
	if err != nil {
		last = q.Now.AddDate(0, 0, aNote)
	}
	if q.Now.After(last.AddDate(0, 0, 1)) {
		id, with = 0, ""
	}
	var answer module.WebhookAnswer
	if id != 0 {
		with = last.Format(time.DateOnly)
		org := q.Company.Text("org")
		answer.Found = []module.Found{{
			Kind: module.RegistrationOrphaned, Title: "Webhook left at GitHub", About: "coverage",
			Said: "GitHub still sends what happens in all of " + org + ", and without the organization token Crewlet can't stop it. " +
				"This note goes away after " + last.Format("2 January 2006") + ".",
			Remedy: "Delete the organization's webhook at GitHub",
			URL:    pageAt(q.Question, "/organizations/"+url.PathEscape(org)+"/settings/hooks/"+strconv.FormatInt(id, 10)),
		}}
	}
	answer.Keep = record(q.Question, id, with)
	return answer
}
