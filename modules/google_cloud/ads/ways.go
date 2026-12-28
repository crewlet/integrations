package ads

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// mostRoots is how many of the accounts are looked into that one is a user of itself. Google lets
// one email into 20.
const mostRoots = 50

// adAccount is one as Google Ads lists it.
type adAccount struct {
	ID, Name, Currency, Zone, Status string

	// Manager says that it holds other accounts, and no campaigns.
	Manager bool

	// Through is the manager account that it is reached through, or itself, and In what that is
	// called.
	Through, In string

	// Role is what one is there, by Google's name for it in the API, and empty where Google does
	// not show it.
	Role string
}

// ranks are the roles that see an account, the least first. One that Google does not show may be
// any, and so counts as the least.
var ranks = []string{"", "READ_ONLY", "STANDARD", "ADMIN"}

// reachable are all accounts that Google lets one in to, by their ID: those that it is a user of,
// and those below a manager among these. An account that is reached in several ways has the one
// with the highest role. An email asks for its role, and none leaves that out.
func reachable(ctx context.Context, c *http.Client, email string) (map[string]adAccount, error) {
	call, err := catalog.New(listed, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	var roots struct {
		Names []string `json:"resourceNames"`
	}
	if err = growth.Make(ctx, c, call, &roots); err != nil {
		// Google refuses one that is a user of no ad account as if it could not sign in.
		if f, is := errors.AsType[*growth.Fault](err); is && slices.Contains(f.Reasons, "NOT_ADS_USER") {
			return nil, nil
		}
		return nil, err
	}
	out := map[string]adAccount{}
	for _, name := range roots.Names[:min(len(roots.Names), mostRoots)] {
		below, err := under(ctx, c, strings.TrimPrefix(name, "customers/"), email)
		if err != nil {
			return nil, err
		}
		for _, a := range below {
			take(out, a)
		}
	}
	return out, nil
}

// under are an account that one is a user of and all that are below it, as what one is there.
func under(ctx context.Context, c *http.Client, root, email string) ([]adAccount, error) {
	role := ""
	if email != "" {
		is, told, err := roleAt(ctx, c, root, email)
		if err != nil || told && !slices.Contains(ranks, is) {
			return nil, err // one that only gets mail, or only sees bills, is in no account
		}
		role = is
	}
	self := adAccount{ID: root, Through: root, In: root, Role: role}
	found, err := search(ctx, c, root, root, "SELECT customer_client.id, customer_client.descriptive_name, customer_client.currency_code, "+
		"customer_client.time_zone, customer_client.status, customer_client.manager FROM customer_client")
	if closed(err) {
		return []adAccount{self}, nil // Google lists it and shows nothing of it, as one that was cancelled
	}
	if err != nil {
		return nil, err
	}
	out := []adAccount{self}
	for _, row := range found {
		of := object(row["customer_client"])
		a := adAccount{ID: digits(of["id"]), Name: str(of["descriptive_name"]), Currency: str(of["currency_code"]), Zone: str(of["time_zone"]),
			Status: str(of["status"]), Manager: truthy(of["manager"]), Through: root, Role: role}
		if a.ID == root {
			self.In = cmp.Or(a.Name, root)
		}
		out = append(out, a)
	}
	for i := range out {
		out[i].In = self.In
	}
	return out, nil
}

// take keeps an account in the best way there is to it, with all that is known of it.
func take(all map[string]adAccount, a adAccount) {
	is, there := all[a.ID]
	switch {
	case a.ID == "":
	case !there || slices.Index(ranks, a.Role) > slices.Index(ranks, is.Role) || a.Role == is.Role && is.Name == "":
		all[a.ID] = a
	}
}

// closed reports whether Google does not show an account that it lists.
func closed(err error) bool {
	return growth.Came(err, module.OutcomeForbidden) || growth.Came(err, module.OutcomeGone) || growth.Came(err, module.OutcomeWrong)
}

// digits is an ID, which Google writes as a text.
func digits(v any) string {
	id := shown(v)
	if account().MatchString("customers/" + id) {
		return id
	}
	return ""
}

// roleAt is what an account at Google is in an ad account that it is a user of. told is false
// where Google does not say, as it need not to one that only reads.
func roleAt(ctx context.Context, c *http.Client, id, email string) (role string, told bool, err error) {
	found, err := search(ctx, c, id, id, "SELECT customer_user_access.access_role FROM customer_user_access WHERE customer_user_access.email_address = "+quoted([]string{email}))
	switch {
	case closed(err):
		return "", false, nil
	case err != nil || len(found) == 0:
		return "", false, err
	}
	return str(lookup(found[0], "customer_user_access.access_role")), true, nil
}

// way is how an ad account is reached, and as what.
type way struct {
	Through string `json:"through"`
	Role    string `json:"role"`
}

// ways are those to an agent's ad accounts, by their ID, as they were at a time.
//
// GOOGLE COUNTS EVERY LOOK against a day's quota, which is small for a new project. So they are
// remembered. An agent's call takes them however old they are, since Google refuses one that is
// wrong, and it is forgotten then ([told]). What the Agents tab says rests on none that is older
// than [believed].
type ways struct {
	At time.Time      `json:"at"`
	To map[string]way `json:"to"`
}

// believed is how long nobody looks again at what an agent reaches, where that is all it is to
// have.
const believed = time.Hour

// has reports whether there is a way to each of these.
func (w ways) has(all []string) bool {
	return !slices.ContainsFunc(all, func(id string) bool { return w.To[id].Through == "" })
}

// remembered is the key of an agent's ways in the module's memory. They are what its own account
// at Google can do, so the key has that in it.
func remembered(a module.Agent) string { return "ways-" + a.Settings.Text("account_id") }

// deskOf is Google Ads as the agent works in it.
func deskOf(ctx context.Context, run *module.Run, q module.Question, a module.Caller) (*desk, error) {
	if len(a.Scope) == 0 {
		return nil, growth.Refuse("You have no ad account. An administrator gives you one on the Agents tab.")
	}
	d := &desk{client: run.HTTP(signed)}
	if _, err := run.Recall(ctx, remembered(a.Agent), &d.ways); err != nil {
		return nil, err
	}
	if d.ways.has(a.Scope) {
		return d, nil
	}
	_, err := d.walk(ctx, run, q, a.Agent, a.Scope)
	return d, growth.Told(err, catalog.At)
}

// walk looks up the ways to these ad accounts and remembers them, and is all that the agent
// reaches.
func (d *desk) walk(ctx context.Context, run *module.Run, q module.Question, a module.Agent, scope []string) (map[string]adAccount, error) {
	all, err := reachable(ctx, d.client, growth.Email(q, a))
	if err != nil {
		return nil, err
	}
	d.ways = ways{At: q.Now, To: map[string]way{}}
	for _, id := range scope {
		if is, there := all[id]; there {
			d.ways.To[id] = way{Through: is.Through, Role: is.Role}
		}
	}
	return all, run.Remember(ctx, remembered(a), d.ways)
}

// told is err as the agent reads it. Where Google does not let it in, the ways are forgotten, so
// that the next call looks for others.
func told(ctx context.Context, run *module.Run, a module.Agent, err error) error {
	if growth.Came(err, module.OutcomeForbidden) {
		if failed := run.Remember(ctx, remembered(a), nil); failed != nil {
			return failed
		}
	}
	return growth.Told(err, catalog.At)
}
