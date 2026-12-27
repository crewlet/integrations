package main

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// zoneNamed is the account's zone of that name, and false where it has none.
func (a api) zoneNamed(ctx context.Context, name string) (zone, bool, error) {
	var got []zone
	if err := a.get(ctx, "/zones", url.Values{"account.id": {a.account}, "name": {zoneKey(name)}}, &got); err != nil {
		return zone{}, false, err
	}
	// The filter is Cloudflare's to apply, and what it answers is held to it.
	i := slices.IndexFunc(got, func(z zone) bool { return zoneKey(z.Name) == zoneKey(name) })
	if i < 0 {
		return zone{}, false, nil
	}
	return got[i], true, nil
}

func zoneStatus(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	z, there, err := apiOf(run, q.Question).zoneNamed(ctx, q.Args["zone"])
	if err != nil || !there || z.Status == "" {
		return module.CheckAnswer{}, err
	}
	// Until then Cloudflare waits for the domain's nameservers.
	return module.CheckAnswer{Values: map[string]string{"status": z.Status}, Pending: z.Status == "initializing" || z.Status == "pending"}, nil
}

// record is one DNS record, without what only its author's words are: comments and tags.
type record struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

// points is whether a record of this type points at an address or a name. What any other
// holds is somebody's words, a key among them.
func points(kind string) bool { return kind == "A" || kind == "AAAA" || kind == "CNAME" }

func dnsRecord(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	in, name, kind := zoneKey(q.Args["zone"]), q.Args["name"], q.Args["type"]
	if name != in && !strings.HasSuffix(name, "."+in) {
		return module.CheckAnswer{}, &module.Refused{Said: name + " is no name in the zone " + in + ".", Remedy: "Name a record of that zone"}
	}
	a := apiOf(run, q.Question)
	z, there, err := a.zoneNamed(ctx, in)
	if err != nil || !there {
		return module.CheckAnswer{}, err
	}
	all, err := list[record](ctx, a, "/zones/"+url.PathEscape(z.ID)+"/dns_records", url.Values{"name": {name}, "type": {kind}}, recordsAPage)
	if err != nil {
		return module.CheckAnswer{}, err
	}
	all = slices.DeleteFunc(all, func(r record) bool { return !strings.EqualFold(r.Name, name) || r.Type != kind })
	values := map[string]string{"exists": strconv.FormatBool(len(all) > 0)}
	if len(all) == 0 || !points(kind) {
		return module.CheckAnswer{Values: values}, nil
	}
	if len(all) == 1 && all[0].Content != "" {
		values["content"] = all[0].Content
	}
	if !slices.ContainsFunc(all, func(r record) bool { return r.Proxied != all[0].Proxied }) {
		values["proxied"] = strconv.FormatBool(all[0].Proxied)
	}
	return module.CheckAnswer{Values: values}, nil
}

// reads is whether the company's token still works and may read with these permissions.
func reads(needs ...permission) func(context.Context, *module.Run, module.HoldsQuestion) (bool, error) {
	return func(ctx context.Context, run *module.Run, q module.HoldsQuestion) (bool, error) {
		a := apiOf(run, q.Question)
		own, shows, err := a.own(ctx)
		switch {
		case came(err, module.OutcomeRefused):
			return false, nil
		case err != nil:
			return false, err
		case own.Status != active:
			return false, nil
		case !shows:
			return true, nil // the company's check has read the zones with it
		}
		groups, err := a.groups(ctx)
		if err != nil {
			var no *module.Refused
			if errors.As(a.reading(err, "the account's permissions", tokensWrite), &no) {
				return false, nil
			}
			return false, err
		}
		return len(catalogue{account: a.account, groups: groups}.unheld(own.Policies, needs)) == 0, nil
	}
}
