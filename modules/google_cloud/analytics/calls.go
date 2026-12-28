package analytics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// secrets are what no agent reads: with it anybody can send events into a property.
var secrets = []string{"secretValue"}

// read makes any call that only reads.
func read(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	if call, _, err = made(ctx, run, q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	r := growth.Reading{Call: call, From: a.From, Secrets: secrets}
	if slices.Contains(lists, call.Op.ID) {
		r.Cut = cut(q.Agent.Scope)
	}
	return catalog.Read(ctx, run, r)
}

// before reads what a call changes, as that is now, for an administrator to read and for the
// engine to compare once it is allowed. A call that makes something has nothing before it.
func before(ctx context.Context, run *module.Run, call *growth.Call) error {
	address := call.Resource()
	if several, is := bindings[call.Op.ID]; is {
		var err error
		if address, err = several.address(call); err != nil {
			return err
		}
	}
	if address == "" {
		return nil
	}
	if err := growth.Do(ctx, run.HTTP(call.Op.As), http.MethodGet, address, nil, &call.Was); err != nil {
		return growth.Told(err, catalog.At)
	}
	return nil
}

// batch is a call that changes several access bindings, which its body names: where in each of
// its requests that is.
type batch struct{ name string }

var bindings = map[string]batch{
	"analyticsadmin.accounts.accessBindings.batchUpdate":   {"accessBinding.name"},
	"analyticsadmin.accounts.accessBindings.batchDelete":   {"name"},
	"analyticsadmin.properties.accessBindings.batchUpdate": {"accessBinding.name"},
	"analyticsadmin.properties.accessBindings.batchDelete": {"name"},
}

// address is where all of them are read at once.
func (b batch) address(call *growth.Call) (string, error) {
	in, err := about(call)
	if err != nil {
		return "", err
	}
	requests, _ := call.Field("requests").([]any)
	if len(requests) == 0 {
		return "", growth.Refuse("%s says in requests of its body which access bindings it is about.", call.Op.ID)
	}
	query := url.Values{}
	for _, v := range requests {
		one, _ := v.(map[string]any)
		name, _ := growth.Lookup(one, b.name).(string)
		if id, under := strings.CutPrefix(name, in[0]+"/accessBindings/"); !under || !growth.IsID(id) {
			return "", growth.Refuse("Each of the requests names a binding of %s in %s, as %s/accessBindings/<id>.", in[0], b.name, in[0])
		}
		query.Add("names", name)
	}
	return adminAPI + "v1alpha/" + in[0] + "/accessBindings:batchGet?" + query.Encode(), nil
}
