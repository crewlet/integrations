package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// noApp is where a resource is that Apple says is in no app, such as a bundle ID that none
// uses. It is the team's.
const noApp = ""

// errElsewhere is a resource that this team doesn't have.
var errElsewhere = errors.New("the team does not have it")

const (
	// highest is how many steps the way up to an app can take. Six is the longest there is.
	highest = 8

	// climbing is how many resources of a call are looked up side by side: 350 prices at a
	// second each take 22 seconds of the minute that a call has.
	climbing = 16

	// searching is how many pages of one list are searched: 4,000 of what stands below a
	// parent, and of the 8,000 price points that Apple has on a page, 900 prices in each of
	// its 175 territories.
	searching = 20
)

// placing finds the app of what one call names.
type placing struct {
	*desk
	named []named
}

// place finds the app that the call is made in, and refuses a call that names anything
// outside of the agent's. All that belongs to an app has to be in one of its own, and all
// else but Apple's own lists takes team_resources.
func (d *desk) place(ctx context.Context, c *call) error {
	all, err := c.names()
	if err != nil {
		return err
	}
	p := placing{d, all}
	p.climbAll(ctx)
	teams, teamsAt := false, ""
	for _, n := range all {
		in := n.ID
		switch {
		case n.Type == "apps":
		case n.Type == apple.BundleID:
			// It has to be one of the agent's, and still the call may be the team's.
			if err = d.bundle(ctx, n.ID); err != nil {
				return at(n.at, err)
			}
			continue
		case apple.Topology().Owned[n.Type]:
			if in, err = p.owned(ctx, n.ref); err != nil {
				return at(n.at, err)
			}
		case common[n.Type]:
			continue
		default:
			in = noApp
		}
		if in == noApp {
			if !teams {
				teams, teamsAt = true, n.at
			}
			continue
		}
		one, err := d.mine(ctx, in)
		if err != nil {
			return at(n.at, err)
		}
		if c.app.ID == "" {
			c.app = one
		}
	}
	switch of := c.target(); {
	case teams && !d.team:
		return at(teamsAt, refuse("%s names what no app owns, and you may work on your apps alone. An administrator changes "+
			"that on the connection's Agents tab, under \"What no app owns\".", c.op.ID))
	case c.app.ID != "", teams, common[of.Type]:
	case of.Type == "apps" && of.ID == "":
		// The team's apps, of which the agent is shown its own.
	case apple.Topology().Owned[of.Type] && of.ID == "":
		return refuse("A list of %s has to name an app: add filter[app]=… with one of yours, or read it below the app, "+
			"with an operation that begins with apps_.", of.Type)
	case !d.team:
		return refuse("%s is about what no app owns, and you may work on your apps alone. An administrator changes that on "+
			"the connection's Agents tab, under \"What no app owns\".", c.op.ID)
	}
	return nil
}

// common are the types of Apple's own lists, which are the same for every team.
var common = map[string]bool{"territories": true, "appCategories": true}

// at is err, a refusal of what stands there in the call's body, saying so.
func at(where string, err error) error {
	r, ok := errors.AsType[*module.Refused](err)
	if where == "" || !ok {
		return err
	}
	return &module.Refused{Said: "In the body at " + where + ": " + r.Said, Remedy: r.Remedy, URL: r.URL}
}

// bundle refuses a bundle ID of none of the agent's apps.
func (d *desk) bundle(ctx context.Context, id string) error {
	for _, again := range []bool{false, true} {
		all, err := d.all(ctx, again)
		if err != nil {
			return told(err)
		}
		if slices.ContainsFunc(all, func(a app) bool { return a.Bundle == id && slices.Contains(d.scope, a.ID) }) {
			return nil
		}
	}
	return refuse("The bundle ID %s is of none of your apps, which are %s.", id, strings.Join(d.scope, ", "))
}

// owned is the app that r is in, one of the agent's or [noApp].
func (p placing) owned(ctx context.Context, r ref) (string, error) {
	in, err := p.appOf(ctx, r)
	switch f, _ := errors.AsType[*fault](err); {
	case f != nil && f.noRole():
		return "", refuse("The role of your key may not read %s, so nobody can tell which app it is in.", r)
	case err != nil && !errors.Is(err, errElsewhere):
		return "", told(err)
	case err == nil && (in == noApp || slices.Contains(p.scope, in)):
		return in, nil
	}
	return "", refuse("%s is in none of your apps (%s), as far as can be found. Read it through the list of its app first.",
		r, strings.Join(p.scope, ", "))
}

// appOf is the app that r is in, [noApp] or [errElsewhere]: up from r where Apple says what
// it belongs to, and else by a search down from the agent's apps.
func (p placing) appOf(ctx context.Context, r ref) (string, error) {
	way, in, placed, err := p.climb(ctx, r)
	if err == nil && !placed {
		in, err = p.search(ctx, way[len(way)-1])
	}
	if err != nil {
		return "", err
	}
	for _, r := range way {
		p.found.put(r, in)
	}
	return in, nil
}

// climb goes up from r. way is r and what is above it, as far as nobody knows its app. in is
// the app they are in where placed, and else the last of way has to be searched for.
func (p placing) climb(ctx context.Context, r ref) (way []ref, in string, placed bool, err error) {
	for range highest {
		if r.Type == "apps" {
			return way, r.ID, true, nil
		}
		if in, placed = p.found.get(r); placed {
			return way, in, true, nil
		}
		way = append(way, r)
		if _, ok := apple.Topology().Upward[r.Type]; !ok {
			return way, "", false, nil
		}
		above, err := p.above(ctx, r)
		if err != nil {
			return nil, "", false, err
		}
		if above == nil {
			return way, noApp, true, nil
		}
		r = *above
	}
	return nil, "", false, refuse("The app of %s was not found in %d steps.", r, highest)
}

// climbAll makes the reads up that placing each resource will ask for, side by side. It
// decides nothing: they are then placed in the order of the call, so a refusal is the same
// every time. A search down is left to that, since one list places many.
func (p placing) climbAll(ctx context.Context) {
	var (
		next atomic.Int64
		stop atomic.Bool
		all  sync.WaitGroup
	)
	for range min(climbing, len(p.named)) {
		all.Go(func() {
			for !stop.Load() {
				i := int(next.Add(1)) - 1
				if i >= len(p.named) {
					return
				}
				if !apple.Topology().Owned[p.named[i].Type] {
					continue
				}
				_, in, placed, err := p.climb(ctx, p.named[i].ref)
				if err != nil || placed && in != noApp && !slices.Contains(p.scope, in) {
					stop.Store(true)
				}
			}
		})
	}
	all.Wait()
}

// above is what r belongs to, next on the way to its app, and nil where Apple says that it
// belongs to nothing.
func (d *desk) above(ctx context.Context, r ref) (*ref, error) {
	return d.reads.do(r, func() (*ref, error) {
		up := apple.Topology().Upward[r.Type]
		rels := strings.Join(up.Rels, ",")
		var doc struct {
			Data struct {
				Relationships map[string]struct {
					Data json.RawMessage `json:"data"`
				} `json:"relationships"`
			} `json:"data"`
		}
		err := d.get(ctx, fill(up.Path, r.ID), url.Values{"include": {rels}, "fields[" + r.Type + "]": {rels}}, &doc)
		if f, ok := errors.AsType[*fault](err); ok && f.status == http.StatusNotFound {
			return nil, errElsewhere
		}
		if err != nil {
			return nil, err
		}
		silent := false
		for _, rel := range up.Rels {
			var to *ref
			switch err := json.Unmarshal(doc.Data.Relationships[rel].Data, &to); {
			case err != nil:
				silent = true
			case to != nil && to.Type != "" && to.ID != "":
				return to, nil
			case to != nil:
				silent = true
			}
		}
		if silent {
			// NOT SAID IS NOT NOTHING, or it would pass for the team's.
			return nil, refuse("Apple did not say which app %s is in, so this can't be held to your apps. Try again, and tell a "+
				"person if it stays so.", r)
		}
		return nil, nil //nolint:nilnil // It belongs to nothing, which is an answer.
	})
}

// search looks for r below each of the agent's apps. A price point is looked for below its
// product alone, since every product has thousands.
func (p placing) search(ctx context.Context, r ref) (string, error) {
	way, ok := apple.Topology().Downward[r.Type]
	if !ok {
		return "", refuse("Nobody can tell which app %s is in.", r)
	}
	last := way[len(way)-1]
	if last.Limit <= apple.Page {
		for _, in := range p.scope {
			if there, err := p.below(ctx, way, in, in, r, nil); there || err != nil {
				return in, err
			}
		}
		return "", errElsewhere
	}
	of := strings.Split(last.Path, "/")[2]
	product, err := p.product(ctx, of)
	if err != nil {
		return "", err
	}
	if product == nil {
		op, _ := apple.Reads(last.Path)
		return "", refuse("%s is found through its product, which this call does not name. Read the price points of the one "+
			"it is of, among the app's %s, with the operation %s and filter[territory], until they show it. Then call again.", r, of, op.ID)
	}
	in, err := p.appOf(ctx, *product)
	if err != nil {
		return "", err
	}
	// Those of the territories that the call names are a page or two of the twenty.
	var where []string
	for _, n := range p.named {
		if n.Type == "territories" {
			where = append(where, n.ID)
		}
	}
	var there bool
	if len(where) > 0 {
		if there, err = p.below(ctx, []apple.Hop{last}, product.ID, in, r, where); there || err != nil {
			return in, err
		}
	}
	// APPLE WANTS THE FILTER ON EVERY SUCH READ, so a read of all names each territory.
	if where, err = p.everywhere(ctx); err != nil {
		return "", err
	}
	if there, err = p.below(ctx, []apple.Hop{last}, product.ID, in, r, where); there || err != nil {
		return in, err
	}
	return "", errElsewhere
}

// territoriesFor is how long the list of Apple's territories is good for. It is the same for
// every team, and a new one is rare.
const territoriesFor = 24 * time.Hour

// everywhere is every territory that Apple has.
func (p placing) everywhere(ctx context.Context) ([]string, error) {
	return p.world.do("territories", func() ([]string, error) {
		var kept struct {
			IDs  []string  `json:"ids"`
			Read time.Time `json:"read"`
		}
		if there, err := p.run.Recall(ctx, "territories", &kept); err == nil && there && p.now.Sub(kept.Read) < territoriesFor {
			return kept.IDs, nil
		}
		all, err := p.children(ctx, apple.Hop{Path: "/v1/territories"}, "", url.Values{})
		if err != nil {
			return nil, err
		}
		if len(all) == 0 {
			return nil, refuse("Apple did not say which territories it has, so no price point can be looked for in all of them. " +
				"Name the territory of the price point in the call.")
		}
		kept.IDs, kept.Read = make([]string, len(all)), p.now
		for i, r := range all {
			kept.IDs[i] = r.ID
		}
		p.remember(ctx, "territories", kept)
		return kept.IDs, nil
	})
}

// product is the resource of that type which the call names, or which something that it
// names is directly below, as an offer is below its subscription. There may be none.
func (p placing) product(ctx context.Context, typ string) (*ref, error) {
	for _, n := range p.named {
		if n.Type == typ {
			return &n.ref, nil
		}
	}
	for _, n := range p.named {
		if _, ok := apple.Topology().Upward[n.Type]; !ok {
			continue
		}
		if above, err := p.above(ctx, n.ref); err != nil || above != nil && above.Type == typ {
			return above, err
		}
	}
	return nil, nil //nolint:nilnil // The call names none, which is an answer.
}

// below goes down from parent, which is the app in or something of it, and reports whether
// it comes to r. What it passes is noted as that app's: of a list of price points only what
// the call names, or one product would push out all else.
func (p placing) below(ctx context.Context, way []apple.Hop, parent, in string, r ref, territories []string) (bool, error) {
	parents := []string{parent}
	for depth, hop := range way {
		query := url.Values{}
		if hop.Limit > apple.Page {
			query.Set("fields["+r.Type+"]", "territory")
			query.Set("filter[territory]", strings.Join(territories, ","))
		}
		var children []string
		for _, parent := range parents {
			all, err := p.children(ctx, hop, parent, query)
			if err != nil {
				return false, err
			}
			there := false
			for _, one := range all {
				if hop.Limit <= apple.Page || slices.ContainsFunc(p.named, func(n named) bool { return n.ref == one }) {
					p.found.put(one, in)
				}
				there = there || depth == len(way)-1 && one == r
				children = append(children, one.ID)
			}
			if there {
				return true, nil
			}
		}
		parents = children
	}
	return false, nil
}

// children are what stands below parent.
func (p placing) children(ctx context.Context, hop apple.Hop, parent string, query url.Values) ([]ref, error) {
	query = maps.Clone(query)
	if !hop.One {
		query.Set("limit", strconv.Itoa(max(hop.Limit, apple.Page)))
	}
	var out []ref
	for range searching {
		var page struct {
			Data  refs `json:"data"`
			Links next `json:"links"`
		}
		err := p.get(ctx, fill(hop.Path, parent), query, &page)
		if f, ok := errors.AsType[*fault](err); ok && f.status == http.StatusNotFound {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		cursor := page.Links.cursor()
		if cursor == "" || hop.One {
			break
		}
		query.Set("cursor", cursor)
	}
	return out, nil
}

// fill is an operation's path for the resource of that ID.
func fill(path, id string) string { return strings.Replace(path, "{id}", url.PathEscape(id), 1) }
