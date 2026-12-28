// Package publisher is what AdMob and AdSense share. A person signs in there for the company, and
// what they reach is publisher accounts, such as pub-1234567890123456.
//
// GOOGLE SEES ONE PERSON, WHICHEVER AGENT ASKS. So nothing but [Hold] keeps an agent to its own
// accounts, and every call goes through it before it is made.
package publisher

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// Auth is the definition's auth that signs as the person who signed in.
const Auth = "company"

var (
	shape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^pub-[0-9]{16}$`) })
	named = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)pub-[0-9]{16}`) })
)

// IsID reports whether v is a publisher account's ID.
func IsID(v string) bool { return shape().MatchString(v) }

// Hold refuses a call that is not in the account that its address names, or whose account is not
// one of the agent's. IDs of Google's have the account in them, such as
// ca-app-pub-1234567890123456/5, so a stranger's shows wherever it stands: in the address, in the
// query, and in the body, as a value or as a name.
func Hold(mine []string, call *growth.Call, account string) error {
	if !slices.Contains(mine, account) {
		return growth.Refuse("%s is none of your accounts, which are %s.", growth.Line(cmp.Or(account, "That"), 40), strings.Join(mine, ", "))
	}
	stranger := ""
	look := func(text string) {
		for _, id := range named().FindAllString(text, -1) {
			if id != account && stranger == "" {
				stranger = id
			}
		}
	}
	for _, v := range call.Path {
		look(v)
	}
	for name, values := range call.Query {
		look(name)
		for _, v := range values {
			look(v)
		}
	}
	texts(call.Body, look)
	if stranger != "" {
		return growth.Refuse("The call is in %s, and names something of %s.", account, growth.Line(stranger, 40))
	}
	return nil
}

func texts(v any, look func(string)) {
	switch v := v.(type) {
	case string:
		look(v)
	case []any:
		for _, one := range v {
			texts(one, look)
		}
	case map[string]any:
		for name, one := range v {
			look(name)
			texts(one, look)
		}
	}
}

// Product is one of the two.
type Product struct {
	// At is what it is called, and API its service.
	At, API string

	// Home is where a person goes there.
	Home string

	// Who may sign in, as Google calls them.
	Who string

	// List are the accounts that the sign-in shows, and Read is one account by its ID.
	List func(ctx context.Context, c *http.Client) ([]Account, error)
	Read func(ctx context.Context, c *http.Client, id string) (Account, error)
}

// Account is a publisher account.
type Account struct {
	ID, Name string

	// Currency is empty where the product does not say it.
	Currency string
	TimeZone string
}

var (
	projectOf = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^projects/([0-9]+)/`) })
	clientOf  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^([0-9]{6,20})-`) })
)

// Elsewhere reports whether the OAuth client is of another project than the identity project.
// Google counts a call for the client's project, so the API has to be on there. A client's ID
// begins with its project's number, as far as Google's own examples show. One that is written
// otherwise says nothing.
func (p Product) Elsewhere(base module.Values) bool {
	project, client := projectOf().FindStringSubmatch(base.Text("provider")), clientOf().FindStringSubmatch(base.Text("client_id"))
	return project != nil && client != nil && project[1] != client[1]
}

// Check is the company's: the API is on, the client is of the project where it is, and the
// person who signed in reaches the accounts that the company names.
func (p Product) Check(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	out, err := growth.Setup{At: p.At, APIs: []string{p.API}, NoReader: true}.Check(ctx, run, q)
	if err != nil {
		return out, err
	}
	if p.Elsewhere(q.Base) {
		out.Found = append(out.Found, module.Found{
			Kind: module.CoveragePartial, Title: "The sign-in client is of another project",
			Said:   "Google counts what Crewlet asks " + p.At + " for the project of the OAuth client, and Crewlet turns the API on in the identity project.",
			Remedy: "Make a client in the identity project and give it on Google Cloud's page, then sign in again",
			URL:    "https://console.cloud.google.com/auth/clients?project=" + q.Base.Text("identity_project"),
		})
	}
	if len(out.Found) > 0 {
		return out, nil // Google would only say again that the API is off
	}
	c := run.HTTP(Auth)
	var reached []string
	for _, id := range q.Company.List("accounts") {
		_, err := p.Read(ctx, c, id)
		switch {
		case err == nil:
			reached = append(reached, id)
		case growth.Came(err, module.OutcomeForbidden) || growth.Came(err, module.OutcomeGone):
			out.Found = append(out.Found, module.Found{
				Kind: module.GrantShort, Title: id + " is out of reach", About: "accounts", URL: p.Home,
				Said:   "Google does not show " + id + " to the person who signed in.",
				Remedy: "Sign in as " + p.Who + " of that account, or take it off the list",
			})
		default:
			return module.CompanyAnswer{}, p.looked(err)
		}
	}
	if len(q.Company.List("accounts")) == 0 {
		all, err := p.List(ctx, c)
		if err != nil {
			return module.CompanyAnswer{}, p.looked(err)
		}
		for _, a := range all {
			reached = append(reached, a.ID)
		}
		if len(reached) == 0 {
			return module.CompanyAnswer{}, &module.Refused{Said: "The person who signed in has no account at " + p.At + ".", Remedy: "Sign in as " + p.Who, URL: p.Home}
		}
	}
	if len(reached) > 0 {
		out.Facts = []module.Fact{{Label: "Accounts", Value: growth.Line(strings.Join(reached, ", "), 400)}}
	}
	return out, nil
}

// looked is an answer of Google's to a look of the company's, as a person reads it.
func (p Product) looked(err error) error {
	f, is := errors.AsType[*growth.Fault](err)
	if !is || f.Outcome != module.OutcomeForbidden {
		return growth.Told(err, p.At)
	}
	return &module.Refused{Said: p.At + " does not let the person who signed in read their accounts" + said(f), Remedy: "Sign in as " + p.Who, URL: p.Home}
}

func said(f *growth.Fault) string {
	if f.Said == "" {
		return "."
	}
	return ": " + f.Said
}

// Offered are the accounts that an agent can be given: those that the company names, or else
// those that the sign-in shows, beside which a person can type others.
func (p Product) Offered(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	ids := q.Company.List("accounts")
	scope := &module.ScopeOffer{Open: len(ids) == 0}
	answer := module.OptionsAnswer{Scope: scope, Where: p.Home}
	all, err := p.List(ctx, run.HTTP(Auth))
	switch {
	case err != nil && len(ids) == 0:
		scope.WhyNot = "Google did not list your accounts. Type an ID, such as pub-1234567890123456."
	case len(ids) == 0:
		for _, a := range all {
			ids = append(ids, a.ID)
		}
		if len(ids) == 0 {
			scope.WhyNot = "The person who signed in has no account at " + p.At + ". Type the ID of one that somebody else has."
		}
	}
	for _, id := range ids {
		entry := module.ScopeEntry{Value: id, Label: id}
		if i := slices.IndexFunc(all, func(a Account) bool { return a.ID == id }); i >= 0 && all[i].Name != "" {
			entry.Label, entry.Detail = growth.Line(all[i].Name, 120), id
		}
		scope.Entries = append(scope.Entries, entry)
	}
	return answer, nil
}

// Told is an answer of Google's as an agent reads it, which signs in as nobody itself. Limited
// says that Google opens the method to some alone, and Needs is the role that it takes.
func (p Product) Told(err error, op growth.Operation, limited bool) error {
	f, is := errors.AsType[*growth.Fault](err)
	if !is {
		return err
	}
	switch f.Outcome {
	case module.OutcomeRefused:
		return growth.Refuse("%s does not take the company's sign-in any more%s An administrator signs in again on its page in Crewlet.", p.At, stop(said(f)))
	case module.OutcomeForbidden:
		if limited {
			return growth.Refuse("%s refused this%s It lets only some companies call %s: one asks its account manager at Google for it.", p.At, stop(said(f)), op.ID)
		}
		return growth.Refuse("%s refused this%s The person who signed in for the company needs there: %s.", p.At, stop(said(f)), cmp.Or(op.Role, "any role"))
	}
	return growth.Told(err, p.At)
}

func stop(text string) string {
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text
}
