package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
)

const (
	mostBody   = 64 << 10
	mostParams = 100
	mostListed = 500  // of a list's items, which is what Meta gives at the most
	mostFields = 2000 // characters of a list of fields

	// mostNamed is how many things a call can name beside its path. Each is read before the
	// call is made.
	mostNamed = 200
)

// asked is what an agent gives for a call.
type asked struct {
	Operation string   `json:"operation"`
	ID        string   `json:"id"`
	Fields    []string `json:"fields"`
	Query     []string `json:"query"`
	Body      string   `json:"body"`
	Account   string   `json:"account"`
	From      float64  `json:"from"`
}

// call is one request of the API.
type call struct {
	op   meta.Operation
	id   string // what stands in the path's place for one
	with params

	// was is what the call is made to, as it is now: the fields that say what the call comes to.
	// It is nil for one that makes something.
	was map[string]any

	// title is how the thing that the call is about is called at Meta.
	title string

	// name is what the later requests of the plan call it by, where one of them needs its id.
	name string
}

func (c *call) path() string { return c.op.At(c.id) }

// updates reports whether the call sets fields of a thing that is there.
func (c *call) updates() bool {
	return c.op.Method != http.MethodDelete && c.ofNode() && !c.op.OfAccount()
}

// ofNode reports whether the path ends with the thing itself, and not with what hangs off it.
func (c *call) ofNode() bool { return strings.HasSuffix(c.op.Path, "}") }

// callOf is the call that an agent asks for.
func callOf(q asked) (*call, error) {
	op, ok := meta.Find(q.Operation)
	switch {
	case !ok:
		return nil, refuse("There is no operation %q. Find one with the tool operations.", inLine(q.Operation, 80))
	case op.Class == meta.Never:
		return nil, refuse("No agent makes %s. %s", op.ID, op.Why)
	case !op.Places() && q.ID != "":
		return nil, refuse("%s takes no id: its path is %s.", op.ID, op.Path)
	case op.OfAccount() && q.ID != "" && accountID(q.ID) == "":
		return nil, refuse("%s takes in id an ad account, which is act_ and its digits.", op.ID)
	case op.Places() && !op.OfAccount() && !isID(q.ID):
		return nil, refuse("%s takes in id what stands in its path %s: letters, digits and . _ ~ : - alone.", op.ID, op.Path)
	}
	c := &call{op: op, id: q.ID, with: params{}}
	if op.Class == meta.Read {
		return c, c.asks(q)
	}
	return c, c.takes(q.Body)
}

// asks reads the fields and the query of a read.
func (c *call) asks(q asked) error {
	for _, one := range q.Query {
		name, value, valued := strings.Cut(one, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !valued {
			return refuse("The query takes name=value, such as limit=50, and %q is none.", inLine(one, 80))
		}
		if name == "fields" {
			q.Fields = append(q.Fields, value)
			continue
		}
		if _, twice := c.with[name]; twice {
			return refuse("The query has %s twice.", inLine(name, 60))
		}
		c.with[name] = opened(value)
	}
	if fields := strings.Join(q.Fields, ","); fields != "" {
		c.with["fields"] = fields
	}
	return c.fits()
}

// takes reads what a change sets.
func (c *call) takes(text string) error {
	if text = strings.TrimSpace(text); text == "" {
		return nil
	}
	if len(text) > mostBody {
		return refuse("The body has %d KiB, and %d are the most.", len(text)>>10, mostBody>>10)
	}
	if err := decode(strings.NewReader(text), &c.with); err != nil || c.with == nil {
		return refuse("%s takes in body one JSON object of its parameters.", c.op.ID)
	}
	for name, v := range c.with {
		c.with[name] = opened(v)
	}
	return c.fits()
}

// fits holds the parameters to what this program can look at. FIELDS INSIDE OF FIELDS ARE REFUSED:
// they follow a thing to another one, in whatever ad account that is.
func (c *call) fits() error {
	if len(c.with) > mostParams {
		return refuse("A call takes %d parameters at the most.", mostParams)
	}
	if v, there := c.with["fields"]; there {
		if err := plainFields(v); err != nil {
			return err
		}
	}
	if v, there := c.with["limit"]; there {
		if n, err := strconv.Atoi(scalar(v)); err != nil || n < 1 || n > mostListed {
			return refuse("limit is 1 to %d.", mostListed)
		}
	}
	for name, v := range c.with {
		if err := sendable(name, v, true); err != nil {
			return err
		}
		if err := printable(name, v); err != nil {
			return err
		}
	}
	return nil
}

func plainFields(v any) error {
	fields := scalar(v)
	if isObject(v) || len(fields) > mostFields || strings.Trim(fields, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_,") != "" {
		return refuse("fields are plain names. Read what hangs off a thing with its own operation, and not with {} or .limit().")
	}
	for name := range strings.SplitSeq(strings.ToLower(fields), ",") {
		if strings.Contains(name, "token") || strings.Contains(name, "secret") {
			return refuse("No agent reads the field %s.", name)
		}
	}
	return nil
}

func printable(name string, v any) error {
	switch v := v.(type) {
	case string:
		if strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
			return refuse("%s has a control character in it.", inLine(name, 60))
		}
	case []any:
		for _, one := range v {
			if err := printable(name, one); err != nil {
				return err
			}
		}
	case map[string]any:
		for k, one := range v {
			if err := printable(k, one); err != nil {
				return err
			}
		}
	}
	return nil
}

// text is an amount or an ID, which Meta writes as a text in one place and as a number in another.
type text string

func (t *text) UnmarshalJSON(from []byte) error {
	if len(from) > 0 && from[0] == '"' {
		return json.Unmarshal(from, (*string)(t))
	}
	if *t = text(from); *t == "null" {
		*t = ""
	}
	return nil
}

// scalar is a value that is no object and no list as a text.
func scalar(v any) string {
	if v == nil || isObject(v) {
		return ""
	}
	return scalarOf(v)
}

func scalarOf(v any) string { return strings.TrimSpace(fmt.Sprint(v)) }

func isObject(v any) bool {
	switch v.(type) {
	case map[string]any, []any, params:
		return true
	}
	return false
}

// reference is something that a call names beside its path.
type reference struct{ key, id string }

// connected are the parameters that name what no ad account owns and an ad account can use, with
// the list of what it can: a Page that it may advertise for, an app, a dataset, an Instagram
// account.
var connected = map[string]string{
	"page_id": "promote_pages", "object_id": "promote_pages", "application_id": "advertisable_applications", "pixel_id": "adspixels",
	"instagram_user_id": "instagram_accounts", "instagram_actor_id": "instagram_accounts",
}

// elsewhere are the parameters that are called an ID and name nothing of Meta's: a shop's article,
// an event, a customer.
var elsewhere = []string{
	"retailer_id", "external_id", "event_id", "external_event_id", "client_id", "order_id", "item_group_id", "partner_id",
	"external_campaign_id", "transaction_id",
}

func namesThing(key string) bool {
	return !slices.Contains(elsewhere, key) && (key == "id" || key == "ids" || strings.HasSuffix(key, "_id") || strings.HasSuffix(key, "_ids"))
}

// names are the things that a call names beside its path: every ad account, wherever it stands,
// whatever a parameter is called an ID of, and what a filter compares an ID to.
func (c *call) names() ([]reference, error) {
	var out []reference
	add := func(key, id string) {
		if one := (reference{key, id}); !slices.Contains(out, one) {
			out = append(out, one)
		}
	}
	var walk func(key string, v any) error
	walk = func(key string, v any) error {
		switch v := opened(v).(type) {
		case []any:
			for _, one := range v {
				if err := walk(key, one); err != nil {
					return err
				}
			}
		case map[string]any:
			if of := scalar(v["field"]); strings.HasSuffix(of, ".id") || strings.HasSuffix(of, "_id") {
				if err := walk(strings.ReplaceAll(strings.TrimSuffix(of, ".id"), ".", "_")+"_id", v["value"]); err != nil {
					return err
				}
			}
			for _, k := range slices.Sorted(maps.Keys(v)) {
				if err := walk(k, v[k]); err != nil {
					return err
				}
			}
		case nil, bool, brought:
		default:
			// SEVERAL CAN STAND IN ONE TEXT, with commas between them, and each is one that Meta reads.
			for one := range strings.SplitSeq(scalarOf(v), ",") {
				switch one = strings.TrimSpace(one); {
				case accountShape().MatchString(one):
					add("account_id", one)
				case !namesThing(key) || one == "":
				case !graphID().MatchString(one):
					return refuse("At %s stands %q, which is no ID at Meta.", inLine(key, 60), inLine(one, 40))
				default:
					add(key, one)
				}
			}
		}
		return nil
	}
	for _, k := range slices.Sorted(maps.Keys(c.with)) {
		if err := walk(k, c.with[k]); err != nil {
			return nil, err
		}
	}
	if len(out) > mostNamed {
		return nil, refuse("The call names %d things, and %d are the most: each is looked at before.", len(out), mostNamed)
	}
	return out, nil
}

// holds is an error where the call names something that is not the agent's. It looks at each before
// the call is made.
func (d *desk) holds(ctx context.Context, c *call) error {
	all, err := c.names()
	if err != nil {
		return err
	}
	return each(len(all), func(i int) error {
		r := all[i]
		if r.key == "account_id" || r.key == "ad_account_id" {
			return d.sameAccount(r.key, accountID(r.id))
		}
		if edge := connected[r.key]; edge != "" && d.at != "" {
			return d.canUse(ctx, edge, r)
		}
		in, err := d.owner(ctx, r.id)
		switch {
		case errors.Is(err, errNobodys) && d.portfolio:
			return nil
		case errors.Is(err, errNobodys):
			return refuse("What stands at %s, %s, is in no ad account, and you have no access to what no ad account owns.", r.key, r.id)
		case err != nil:
			return told(err)
		}
		return d.sameAccount(r.key, in)
	})
}

// sameAccount is an error for an ad account that a call names and is not made in.
func (d *desk) sameAccount(key, in string) error {
	if d.at == "" {
		return d.within(in)
	}
	if in != d.at {
		return refuse("What stands at %s is in the ad account %s, and the call is made in %s.", key, in, d.at)
	}
	return nil
}

const (
	// usesFor is how long an ad account's lists of what it can use are good for. Somebody
	// connects a Page or an app rarely.
	usesFor = 10 * time.Minute

	// mostUses is how many pages of one are read: 1,000 things.
	mostUses = 10
)

// canUse is an error for what the ad account of the call is not connected to.
func (d *desk) canUse(ctx context.Context, edge string, r reference) error {
	ids, err := d.uses.do(edge, func() ([]string, error) {
		var kept struct {
			IDs  []string  `json:"ids"`
			Read time.Time `json:"read"`
		}
		key := "uses/" + d.at + "/" + edge
		if there, err := d.run.Recall(ctx, key, &kept); err == nil && there && d.now.Sub(kept.Read) < usesFor {
			return kept.IDs, nil
		}
		kept.IDs, kept.Read = []string{}, d.now
		if _, err := every(ctx, d.api, at(d.at, edge), params{"fields": "id", "limit": 100}, mostUses, func(one struct {
			ID text `json:"id"`
		}) (bool, error) {
			kept.IDs = append(kept.IDs, string(one.ID))
			return true, nil
		}); err != nil {
			return nil, err
		}
		d.remember(ctx, key, kept)
		return kept.IDs, nil
	})
	if err != nil {
		return told(err)
	}
	if !slices.Contains(ids, r.id) {
		return refuse("What stands at %s, %s, is not among what the ad account %s can use (%s). A person connects it in Business Settings.",
			r.key, r.id, d.at, strings.ReplaceAll(edge, "_", " "))
	}
	return nil
}
