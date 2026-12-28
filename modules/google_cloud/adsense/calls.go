package adsense

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

// owner is the account that a call is made in, and below those under it that its address names:
// the Platform API's first version writes the platform's own account as the platform.
func owner(call *growth.Call) (in string, below []string) {
	if strings.HasPrefix(call.Op.URL, platform+"/platforms/") {
		return call.Path["platformsId"], []string{call.Path["accountsId"]}
	}
	return call.Path["accountsId"], []string{call.Path["childAccountsId"]}
}

// made is the call, held to the agent's accounts and to what Google documents. Nothing is asked
// of Google that did not go through here.
func made(mine []string, call *growth.Call, err error) (*growth.Call, error) {
	if err != nil {
		return nil, err
	}
	for name := range call.Query {
		if !slices.Contains(takes(call.Op), growth.LowerCamel(name)) {
			return nil, growth.Refuse("%s takes no %s in its query.", call.Op.ID, growth.Line(name, 40))
		}
	}
	in, below := owner(call)
	if len(call.Path) == 0 { // the list of all accounts, which is cut to the agent's
		return call, nil
	}
	if err := publisher.Hold(mine, call, in, below...); err != nil {
		return nil, err
	}
	if masks[call.Op.ID] != nil {
		return call, masked(call)
	}
	return call, nil
}

// masked refuses a change without a mask, which would put the body in the place of all there is,
// and one whose body has something else than the mask names.
func masked(call *growth.Call) error {
	known, n := masks[call.Op.ID], 0
	for _, values := range call.Query { // the mask alone: made refuses any other
		for _, path := range strings.Split(strings.Join(values, ","), ",") {
			path = strings.TrimSpace(path)
			if !slices.Contains(known, growth.LowerCamel(path)) {
				return growth.Refuse("updateMask names each field that changes, and %q is none of %s.", growth.Line(path, 80), strings.Join(known, ", "))
			}
			if call.Field(path) == nil {
				return growth.Refuse("updateMask names %s, so the body has to say what it will be.", path)
			}
			n++
		}
	}
	if n == 0 {
		return growth.Refuse("%s takes updateMask in its query: the fields that change, of %s.", call.Op.ID, strings.Join(known, ", "))
	}
	if name := call.Field("name"); name != nil && name != any(resource(call)) {
		return growth.Refuse("The call changes %s, and its body names %v.", resource(call), name)
	}
	if call.Op.ID == movesSite {
		_, err := groupOf(call, call.Field("platformGroup"))
		return err
	}
	return nil
}

// resource is Google's name of what a call's address is about, such as accounts/pub-1/sites/a.
func resource(call *growth.Call) string {
	_, name, _ := strings.Cut(strings.TrimPrefix(call.URL(), "https://"), "/")
	_, name, _ = strings.Cut(name, "/")
	return name
}

// groupOf is the ID of a group of the platform that the call is about.
func groupOf(call *growth.Call, name any) (string, error) {
	at := "accounts/" + call.Path["accountsId"] + "/platforms/" + call.Path["platformsId"] + "/groups/"
	text, _ := name.(string)
	id, is := strings.CutPrefix(text, at)
	if !is || !growth.IsID(id) {
		return "", growth.Refuse("platformGroup is one of the site's own platform, written %s<group>, and not %q.", at, growth.Line(text, 120))
	}
	return id, nil
}

func told(err error, op growth.Operation) error { return product.Told(err, op, limited(op)) }

// answer makes a call that only reads.
func answer(ctx context.Context, run *module.Run, mine []string, call *growth.Call, from float64) (any, error) {
	r := growth.Reading{Call: call, From: from, Told: func(err error) error { return told(err, call.Op) }}
	if len(call.Path) == 0 {
		r.Cut = func(all any) (any, error) {
			of, is := all.(map[string]any)
			if !is {
				return nil, errors.New("the list of accounts is no JSON object")
			}
			some, _ := of["accounts"].([]any)
			of["accounts"] = slices.DeleteFunc(some, func(v any) bool {
				one, _ := v.(map[string]any)
				name, _ := one["name"].(string)
				return !slices.Contains(mine, strings.TrimPrefix(name, "accounts/"))
			})
			return of, nil
		}
	}
	return catalog.Read(ctx, run, r)
}

// read makes any call that only reads.
func read(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	if call, err = made(q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	return answer(ctx, run, q.Agent.Scope, call, a.From)
}

// in is what the tools below take to say where they are at work.
type in struct {
	Account string `json:"account"`
	Client  string `json:"ad_client"`
	Unit    string `json:"ad_unit"`
	Channel string `json:"channel"`
}

func (a in) path() map[string]string {
	out := map[string]string{"accountsId": a.Account}
	for name, v := range map[string]string{"adclientsId": a.Client, "adunitsId": a.Unit, "customchannelsId": a.Channel} {
		if v != "" {
			out[name] = v
		}
	}
	return out
}

// lists is the tool for one of Google's lists of an account or of an ad client.
func lists(id string) module.Tool {
	return func(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
		var a struct {
			in
			Page     string  `json:"page"`
			Language string  `json:"language"`
			From     float64 `json:"from"`
		}
		if err := json.Unmarshal(q.Args, &a); err != nil {
			return nil, err
		}
		op, _ := catalog.Find(id)
		query := url.Values{}
		if slices.Contains(takes(op), "pageSize") {
			query.Set("pageSize", "100")
		}
		for name, v := range map[string]string{"pageToken": a.Page, "languageCode": a.Language} {
			if v != "" {
				query.Set(name, v)
			}
		}
		call, err := catalog.New(id, a.path(), query, nil)
		if call, err = made(q.Agent.Scope, call, err); err != nil {
			return nil, err
		}
		return answer(ctx, run, q.Agent.Scope, call, a.From)
	}
}

// adCode is what a page has to carry: an ad unit's own code, or that of the whole ad client.
func adCode(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a in
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	id := "adsense.accounts.adclients.getAdcode"
	if a.Unit != "" {
		id = "adsense.accounts.adclients.adunits.getAdcode"
	}
	call, err := catalog.New(id, a.path(), nil, nil)
	if call, err = made(q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	return answer(ctx, run, q.Agent.Scope, call, 0)
}

// before reads what a call changes, as it is now.
func before(ctx context.Context, run *module.Run, call *growth.Call) error {
	id := getters[call.Op.ID]
	if id == "" {
		return nil
	}
	is, err := get(ctx, run, id, call.Path)
	call.Was = is
	return err
}

// get reads one thing by the method that does, with those of the names that its address has.
func get(ctx context.Context, run *module.Run, id string, path map[string]string) (map[string]any, error) {
	op, _ := catalog.Find(id)
	some := map[string]string{}
	for name, v := range path {
		if strings.Contains(op.URL, "{"+name+"}") {
			some[name] = v
		}
	}
	call, err := catalog.New(id, some, nil, nil)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err = growth.Do(ctx, run.HTTP(publisher.Auth), http.MethodGet, call.URL(), nil, &out); err != nil {
		return nil, told(err, op)
	}
	return out, nil
}
