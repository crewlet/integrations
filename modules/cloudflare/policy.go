package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// What a permission is given on, in Cloudflare's words.
const (
	onAccount = "com.cloudflare.api.account"
	onZone    = "com.cloudflare.api.account.zone"
)

// policy is one statement of what a token may do. Its resources are Cloudflare's own
// shape: a key for each, with "*" or more of the same under it.
type policy struct {
	Effect    string         `json:"effect"`
	Groups    []groupRef     `json:"permission_groups"`
	Resources map[string]any `json:"resources"`
}

type groupRef struct {
	ID string `json:"id"`
}

// catalogue is what the account has to give: its permissions and its zones, and which of
// those the company chose.
type catalogue struct {
	account string
	groups  []group
	zones   []zone
	chosen  []string // the ids of the company's zones, sorted. nil is every zone
	unknown []string // the zones the company names and the account doesn't have
}

func newCatalogue(account string, groups []group, zones []zone, named []string) catalogue {
	c := catalogue{account: account, groups: groups, zones: zones}
	if len(named) == 0 {
		return c
	}
	c.chosen = []string{}
	for _, name := range named {
		if id := c.zoneID(name); id != "" {
			c.chosen = append(c.chosen, id)
		} else {
			c.unknown = append(c.unknown, zoneKey(name))
		}
	}
	slices.Sort(c.chosen)
	c.chosen = slices.Compact(c.chosen)
	return c
}

func (c catalogue) zoneID(name string) string {
	if i := slices.IndexFunc(c.zones, func(z zone) bool { return zoneKey(z.Name) == zoneKey(name) }); i >= 0 {
		return c.zones[i].ID
	}
	return ""
}

// reach is the names of the zones that an agent can reach, sorted.
func (c catalogue) reach() []string {
	var names []string
	for _, z := range c.zones {
		if c.chosen == nil || slices.Contains(c.chosen, z.ID) {
			names = append(names, zoneKey(z.Name))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// ids are the groups of exactly this name that a token can be given on scope.
func (c catalogue) ids(name, scope string) []string {
	var ids []string
	for _, g := range c.groups {
		if (g.Selectable == nil || *g.Selectable) && g.Name == name && slices.Contains(g.Scopes, scope) {
			ids = append(ids, g.ID)
		}
	}
	return ids
}

func (c catalogue) offers(name string) bool {
	return len(c.ids(name, onAccount))+len(c.ids(name, onZone)) > 0
}

// lacking are the permissions that the account doesn't offer.
func (c catalogue) lacking(of []permission) []string {
	var names []string
	for _, p := range of {
		if !c.offers(p.name) {
			names = append(names, p.name)
		}
	}
	return names
}

// unheld are the permissions among these that the policies don't give. One the account
// doesn't offer is not among them: nobody could add it.
func (c catalogue) unheld(by []policy, of []permission) []permission {
	held := map[string]bool{}
	for _, p := range by {
		if p.Effect == "allow" {
			for _, g := range p.Groups {
				held[g.ID] = true
			}
		}
	}
	var out []permission
	for _, p := range of {
		ids := append(c.ids(p.name, onAccount), c.ids(p.name, onZone)...)
		if len(ids) > 0 && !slices.ContainsFunc(ids, func(id string) bool { return held[id] }) {
			out = append(out, p)
		}
	}
	return out
}

func (c catalogue) wholeAccount() map[string]any {
	return map[string]any{onAccount + "." + c.account: "*"}
}

// companyZones is every zone that an agent reaches: those the company chose, or all.
func (c catalogue) companyZones() map[string]any {
	if c.chosen == nil {
		return map[string]any{onAccount + "." + c.account: map[string]any{onZone + ".*": "*"}}
	}
	return theseZones(c.chosen)
}

func theseZones(ids []string) map[string]any {
	of := map[string]any{}
	for _, id := range ids {
		of[onZone+"."+id] = "*"
	}
	return of
}

// key is resources as one text. The keys of a JSON object are sorted at every depth.
func key(resources map[string]any) string {
	text, _ := json.Marshal(resources)
	return string(text)
}

// policies is what a token with this access holds, always written the same way: one
// statement for each set of resources, its groups sorted.
//
// A zone the account doesn't have is left out and never guessed at. A token of a company
// that chose none of those there reaches no zone, and not every one.
func (c catalogue) policies(want module.Access) ([]policy, error) {
	groups, on := map[string][]string{}, map[string]map[string]any{}
	add := func(resources map[string]any, ids []string) {
		if len(ids) > 0 && len(resources) > 0 {
			k := key(resources)
			on[k], groups[k] = resources, append(groups[k], ids...)
		}
	}
	may := at(want.Level)
	if may == nil {
		return nil, fmt.Errorf("there is no level %q", want.Level)
	}
	if lacking := c.lacking(may); len(lacking) > 0 {
		return nil, fmt.Errorf("this account is offered no permission %s", and(lacking))
	}
	for _, p := range may {
		add(c.wholeAccount(), c.ids(p.name, onAccount))
		add(c.companyZones(), c.ids(p.name, onZone))
	}
	for _, g := range want.Grants {
		account, zones := c.ids(g.Permission, onAccount), c.ids(g.Permission, onZone)
		on := c.companyZones()
		switch {
		case never(g.Permission):
			return nil, fmt.Errorf("%s is given to no agent", shown(g.Permission))
		case len(account)+len(zones) == 0:
			return nil, fmt.Errorf("this account is offered no permission %s", g.Permission)
		case len(g.Scope) > 0 && len(zones) == 0:
			return nil, fmt.Errorf("%s holds for the account and takes no zone", shown(g.Permission))
		case len(g.Scope) > 0:
			var ids []string
			for _, name := range g.Scope {
				id := c.zoneID(name)
				if id == "" || c.chosen != nil && !slices.Contains(c.chosen, id) {
					return nil, fmt.Errorf("%s is not one of the company's zones at Cloudflare", name)
				}
				ids = append(ids, id)
			}
			on = theseZones(ids)
		}
		add(c.wholeAccount(), account)
		add(on, zones)
	}
	var out []policy
	for _, k := range slices.Sorted(maps.Keys(groups)) {
		ids := slices.Clone(groups[k])
		slices.Sort(ids)
		p := policy{Effect: "allow", Resources: on[k]}
		for _, id := range slices.Compact(ids) {
			p.Groups = append(p.Groups, groupRef{ID: id})
		}
		out = append(out, p)
	}
	return out, nil
}

// same is whether two tokens' policies give the same.
func same(a, b []policy) bool { return slices.Equal(statements(a), statements(b)) }

func statements(of []policy) []string {
	var out []string
	for _, p := range of {
		var ids []string
		for _, g := range p.Groups {
			ids = append(ids, g.ID)
		}
		slices.Sort(ids)
		out = append(out, strings.ToLower(p.Effect)+" "+strings.Join(slices.Compact(ids), ",")+" "+key(p.Resources))
	}
	slices.Sort(out)
	return out
}

// access is what a token's policies are, in the words an agent's access is chosen in.
//
// WHAT WAS LAST GIVEN COMES FIRST: grants beside a level can add up to a higher one, and
// read as that they would be taken off and given again for ever. Otherwise it is the
// highest level they hold whole, and all else as a grant, which the engine then puts right.
func (c catalogue) access(held []policy, applied *module.Access) module.Access {
	if applied != nil {
		if given, err := c.policies(*applied); err == nil && same(held, given) {
			return *applied
		}
	}
	type part struct{ id, on string }
	have, on := map[part]bool{}, map[string]map[string]any{}
	for _, p := range held {
		if !strings.EqualFold(p.Effect, "allow") {
			return module.Access{} // it takes something away again, so it is no level
		}
		k := key(p.Resources)
		on[k] = p.Resources
		for _, g := range p.Groups {
			have[part{g.ID, k}] = true
		}
	}
	var out module.Access
	for _, l := range slices.Backward(levels) {
		of, err := c.policies(module.Access{Level: l.value})
		if err != nil {
			continue
		}
		var want []part
		for _, p := range of {
			for _, g := range p.Groups {
				want = append(want, part{g.ID, key(p.Resources)})
			}
		}
		if len(want) == 0 || slices.ContainsFunc(want, func(p part) bool { return !have[p] }) {
			continue
		}
		out.Level = l.value
		for _, p := range want {
			delete(have, p)
		}
		break
	}
	seen := map[string]bool{}
	for p := range have {
		g := module.Grant{Permission: c.name(p.id)}
		if p.on != key(c.wholeAccount()) && p.on != key(c.companyZones()) {
			g.Scope = c.names(on[p.on])
		}
		if k := g.Permission + " " + strings.Join(g.Scope, " "); !seen[k] {
			seen[k] = true
			out.Grants = append(out.Grants, g)
		}
	}
	slices.SortFunc(out.Grants, func(a, b module.Grant) int {
		return strings.Compare(a.Permission+" "+strings.Join(a.Scope, " "), b.Permission+" "+strings.Join(b.Scope, " "))
	})
	return out
}

func (c catalogue) name(id string) string {
	if i := slices.IndexFunc(c.groups, func(g group) bool { return g.ID == id }); i >= 0 {
		return c.groups[i].Name
	}
	return id
}

// names are the zones of these resources. What is no zone of the account stays as
// Cloudflare wrote it, and so never reads as one that it is not.
func (c catalogue) names(resources map[string]any) []string {
	var out []string
	for k := range resources {
		name := k
		if id, ok := strings.CutPrefix(k, onZone+"."); ok {
			if i := slices.IndexFunc(c.zones, func(z zone) bool { return z.ID == id }); i >= 0 {
				name = zoneKey(c.zones[i].Name)
			}
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
