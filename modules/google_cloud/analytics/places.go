package analytics

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// lists are the methods that are about no one property. What they answer is cut to the agent's
// own.
var lists = []string{"analyticsadmin.accountSummaries.list", "analyticsadmin.properties.list"}

// opens is the one method that is about nothing that there is: it opens a new account, once
// somebody has accepted Google's terms for it.
const opens = "analyticsadmin.accounts.provisionAccountTicket"

// naming is where a body says what its call is about: in what it is made, where the address has
// no property and no account, and what else it reaches.
type naming struct{ in, also string }

var inBody = map[string]naming{
	"analyticsadmin.properties.create":                           {in: "parent"},
	"analyticsadmin.properties.createRollupProperty":             {in: "rollupProperty.parent", also: "sourceProperties"},
	"analyticsadmin.properties.provisionSubproperty":             {in: "subproperty.parent"},
	"analyticsadmin.properties.rollupPropertySourceLinks.create": {also: "sourceProperty"},
	"analyticsadmin.properties.subpropertyEventFilters.create":   {also: "applyToProperty"},
	"analyticsadmin.properties.subpropertyEventFilters.patch":    {also: "applyToProperty"},
	"analyticsdata.properties.audienceExports.create":            {also: "audience"},
	"analyticsdata.properties.audienceLists.create":              {also: "audience"},
	"analyticsdata.properties.recurringAudienceLists.create":     {also: "audience"},
}

// place is a property or an account, and whatever is in one: properties/1/audiences/2.
var place = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^((?:properties|accounts)/[0-9]{1,20})(?:/[A-Za-z0-9_.~-]+/[A-Za-z0-9_.~:-]+)*$`)
})

// property is one of Google Analytics, in its account.
type property struct {
	ID, Name             string
	Account, AccountName string // the account's number and name
}

// known are all properties that an account at Google reaches, by their IDs.
func known(ctx context.Context, c *http.Client) (map[string]property, error) {
	out := map[string]property{}
	query := url.Values{"pageSize": {"200"}}
	for {
		var page struct {
			Accounts []struct {
				Account    string `json:"account"`
				Name       string `json:"displayName"`
				Properties []struct {
					Property string `json:"property"`
					Name     string `json:"displayName"`
				} `json:"propertySummaries"`
			} `json:"accountSummaries"`
			Next string `json:"nextPageToken"`
		}
		if err := growth.Do(ctx, c, http.MethodGet, adminAPI+"v1beta/accountSummaries?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, a := range page.Accounts {
			for _, p := range a.Properties {
				id := strings.TrimPrefix(p.Property, "properties/")
				out[id] = property{ID: id, Name: p.Name, Account: strings.TrimPrefix(a.Account, "accounts/"), AccountName: a.Name}
			}
		}
		if page.Next == "" {
			return out, nil
		}
		query.Set("pageToken", page.Next)
	}
}

// about is every property and account that a call reaches, as properties/1 or accounts/1. What it
// is made in comes first.
func about(call *growth.Call) ([]string, error) {
	var out []string
	named := inBody[call.Op.ID]
	switch {
	case call.Path["propertiesId"] != "":
		out = append(out, "properties/"+call.Path["propertiesId"])
	case call.Path["accountsId"] != "":
		out = append(out, "accounts/"+call.Path["accountsId"])
	case named.in != "":
		in, _ := call.Field(named.in).(string)
		if m := place().FindStringSubmatch(in); m == nil || m[1] != in {
			return nil, growth.Refuse("%s says in %s of its body what it is made in, as accounts/<id> or properties/<id>.", call.Op.ID, named.in)
		}
		out = append(out, in)
	}
	if named.also == "" || call.Field(named.also) == nil {
		return out, nil
	}
	all, several := call.Field(named.also).([]any)
	if !several {
		all = []any{call.Field(named.also)}
	}
	for _, v := range all {
		name, _ := v.(string)
		m := place().FindStringSubmatch(name)
		if m == nil {
			return nil, growth.Refuse("%s in the body is properties/<id>, or something in one, such as properties/<id>/audiences/<id>.", named.also)
		}
		out = append(out, m[1])
	}
	return out, nil
}

// made is the call of a method that reaches nothing but the agent's own properties, and what it
// is about: empty for a method that lists them, and for the one that opens an account.
//
// NOTHING BUT THE LIST OF PROPERTIES IS READ BEFORE THIS. The agent's account may be a user of
// more of them than the company gave the agent, since a person adds it. A call about an account
// reaches every property in it, so all of those have to be the agent's.
func made(ctx context.Context, run *module.Run, mine []string, call *growth.Call, err error) (*growth.Call, string, error) {
	if err != nil {
		return nil, "", err
	}
	if len(mine) == 0 {
		return nil, "", growth.Refuse("You have no property. An administrator gives you one on the Agents tab.")
	}
	if slices.Contains(lists, call.Op.ID) || call.Op.ID == opens {
		return call, "", nil
	}
	in, err := about(call)
	if err != nil {
		return nil, "", err
	}
	if len(in) == 0 {
		return nil, "", growth.Refuse("%s names no property, so it can't be held to yours.", call.Op.ID)
	}
	for _, one := range in {
		if id, is := strings.CutPrefix(one, "properties/"); is {
			if !slices.Contains(mine, id) {
				return nil, "", growth.Refuse("Property %s is none of yours, which are %s.", id, growth.Line(strings.Join(mine, ", "), 1000))
			}
			continue
		}
		if err = whole(ctx, run, mine, strings.TrimPrefix(one, "accounts/")); err != nil {
			return nil, "", err
		}
	}
	return call, in[0], nil
}

// whole refuses an account that has a property which is not the agent's, or none that is.
func whole(ctx context.Context, run *module.Run, mine []string, account string) error {
	all, err := known(ctx, run.HTTP(asReader))
	if err != nil {
		return growth.Told(err, catalog.At)
	}
	some := false
	for id, p := range all {
		switch {
		case p.Account != account:
		case !slices.Contains(mine, id):
			return growth.Refuse("Account %s has properties that are not yours, and this reaches every one of them.", account)
		default:
			some = true
		}
	}
	if !some {
		return growth.Refuse("Account %s has none of your properties.", account)
	}
	return nil
}

// cut leaves of a list the agent's own properties, and the accounts that have one.
func cut(mine []string) func(any) (any, error) {
	own := func(name string) func(any) bool {
		return func(v any) bool {
			one, _ := v.(map[string]any)
			at, _ := one[name].(string)
			return !slices.Contains(mine, strings.TrimPrefix(at, "properties/"))
		}
	}
	return func(all any) (any, error) {
		answer, is := all.(map[string]any)
		if !is {
			return nil, errors.New("the list of Google Analytics is no JSON object")
		}
		if all, is := answer["properties"].([]any); is {
			answer["properties"] = slices.DeleteFunc(all, own("name"))
		}
		if all, is := answer["accountSummaries"].([]any); is {
			answer["accountSummaries"] = slices.DeleteFunc(all, func(v any) bool {
				one, _ := v.(map[string]any)
				of, _ := one["propertySummaries"].([]any)
				of = slices.DeleteFunc(of, own("property"))
				if len(of) > 0 {
					one["propertySummaries"] = of
				}
				return len(of) == 0
			})
		}
		return answer, nil
	}
}
