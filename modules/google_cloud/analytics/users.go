package analytics

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	// asAdministrator is the company's kept value that an Administrator signs in for, and the auth
	// that signs with it.
	asAdministrator = "administrator"

	// roleOf is what stands before a role in a binding, which is what Google calls it that
	// somebody is a user of a property or of an account.
	roleOf = "predefinedRoles/"
)

// ranks are the levels, least first, and comes which of them a role is as good as.
var (
	ranks = []string{"read", "market", "operate", "administer"}
	comes = map[string]int{"viewer": 0, "analyst": 0, "marketer": 1, "editor": 2, "admin": 3}
)

// grants is the role by which Google's API gives a level. IT HAS NO Marketer, so a person gives that.
var grants = map[string]string{"read": "viewer", "operate": "editor", "administer": "editor"}

// binding is who is what at a property or an account.
type binding struct {
	Name  string   `json:"name,omitempty"`
	User  string   `json:"user"`
	Roles []string `json:"roles"`
}

// rank is the best of its roles, and less than any for one that has none.
func (b binding) rank() int {
	best := -1
	for _, role := range b.Roles {
		if n, is := comes[strings.TrimPrefix(role, roleOf)]; is {
			best = max(best, n)
		}
	}
	return best
}

// keeps are its roles that hold something back, such as what the company spends. They stay beside
// whatever role it is given.
func (b binding) keeps() []string {
	return slices.DeleteFunc(slices.Clone(b.Roles), func(role string) bool {
		_, is := comes[strings.TrimPrefix(role, roleOf)]
		return is
	})
}

// bound is the binding of the account with this email at a property or an account, and an empty one
// where it has none.
func bound(ctx context.Context, c *http.Client, at, email string) (binding, error) {
	query := url.Values{"pageSize": {"500"}}
	for {
		var page struct {
			Bindings []binding `json:"accessBindings"`
			Next     string    `json:"nextPageToken"`
		}
		if err := growth.Do(ctx, c, http.MethodGet, adminAPI+"v1alpha/"+at+"/accessBindings?"+query.Encode(), nil, &page); err != nil {
			return binding{}, err
		}
		for _, b := range page.Bindings {
			if strings.EqualFold(b.User, email) {
				return b, nil
			}
		}
		if page.Next == "" {
			return binding{}, nil
		}
		query.Set("pageToken", page.Next)
	}
}

// levels fills in, for the properties that the agent has or had last, the level that its account
// comes to. all are those that the account reaches.
//
// ONE WHOSE USERS THE ADMINISTRATOR DOES NOT SEE STAYS AS IT IS, without a level, as all of them are
// where nobody is signed in.
func levels(ctx context.Context, run *module.Run, q module.Question, m module.Member, all map[string]property, out map[string]string) error {
	c, email := run.HTTP(asAdministrator), growth.Email(q, m.Agent)
	read := map[string]int{} // by property or account
	rank := func(at string) (int, error) {
		if n, is := read[at]; is {
			return n, nil
		}
		b, err := bound(ctx, c, at, email)
		if err != nil && !growth.Unseen(err) {
			return 0, err
		}
		read[at] = b.rank()
		return read[at], nil
	}
	asked := slices.Clone(m.Scope)
	if m.Applied != nil {
		asked = append(asked, m.Applied.Scope...)
	}
	for _, id := range asked {
		p, reached := all[id]
		if !reached {
			continue
		}
		own, err := rank("properties/" + id)
		if err != nil {
			return err
		}
		if !slices.Contains(m.Scope, id) {
			if own >= 0 {
				out[id] = ranks[own]
			}
			continue
		}
		inherited, err := rank("accounts/" + p.Account)
		if err != nil {
			return err
		}
		out[id] = comesTo(m.Level, own, inherited)
	}
	return nil
}

// comesTo is the level of an account with one role at a property itself and one at the account that
// the property is in, which holds at all of that. It is the agent's own level where they are what
// that needs, and empty where neither shows.
//
// A ROLE OF ITS OWN ABOVE THE LEVEL IS SAID, since it can be lowered here. One that comes from the
// account can't be: somebody gave it there for more than this property. An Administrator is no more
// than the last level, though Crewlet makes nobody one: a person does, for changes of access.
func comesTo(level string, own, inherited int) string {
	needs := comes[grants[level]]
	if level == "market" {
		needs = comes["marketer"]
	}
	switch best := max(own, inherited); {
	case own > needs:
		return ranks[own]
	case best >= needs:
		return level
	case best < 0:
		return ""
	default:
		return ranks[best]
	}
}

// putIn makes the agent's account what its level needs at these properties.
func putIn(ctx context.Context, run *module.Run, q module.Question, m module.Member, entries []string) (growth.Left, error) {
	role, can := grants[m.Level]
	if !can {
		return growth.Left{Entries: entries, Barred: true}, nil
	}
	c, email := run.HTTP(asAdministrator), growth.Email(q, m.Agent)
	return growth.Each(entries, func(id string) error {
		at := "properties/" + url.PathEscape(id)
		has, err := bound(ctx, c, at, email)
		if err != nil {
			return err
		}
		wants := binding{Name: has.Name, User: email, Roles: append([]string{roleOf + role}, has.keeps()...)}
		if has.Name == "" {
			return growth.Do(ctx, c, http.MethodPost, adminAPI+"v1alpha/"+at+"/accessBindings", wants, nil)
		}
		return growth.Do(ctx, c, http.MethodPatch, adminAPI+"v1alpha/"+has.Name, wants, nil)
	})
}

// takeOut takes the agent's account out of these properties. What it has by their account stays,
// since that is about more than these.
func takeOut(ctx context.Context, run *module.Run, q module.Question, m module.Member, entries []string) (growth.Left, error) {
	c, email := run.HTTP(asAdministrator), growth.Email(q, m.Agent)
	return growth.Each(entries, func(id string) error {
		has, err := bound(ctx, c, "properties/"+url.PathEscape(id), email)
		if err == nil && has.Name != "" {
			err = growth.Do(ctx, c, http.MethodDelete, adminAPI+"v1alpha/"+has.Name, nil, nil)
		}
		if growth.Came(err, module.OutcomeGone) {
			return nil // the property is gone, or somebody was quicker
		}
		return err
	})
}
