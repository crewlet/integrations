package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// desk is what one agent has at Apple for one run: its ad accounts, the one that its call is
// made in, and what the company's API user may do there.
type desk struct {
	*api
	scope []string

	// at is the ad account of the call, and empty for one that is about the organization.
	at    account
	roles []string

	known details // of the ad account, once they are read
	looks once[string, map[string]any]
}

// account is an ad account as the API user's list of them has it.
type account struct {
	ID    string   `json:"id"`
	Name  string   `json:"name,omitempty"`
	Org   string   `json:"org,omitempty"`
	Roles []string `json:"roles,omitempty"`
}

func (a account) String() string {
	if a.Name == "" {
		return "the ad account " + a.ID
	}
	return a.Name + " (" + a.ID + ")"
}

func deskOf(run *module.Run, of module.Caller, now time.Time) *desk {
	return &desk{api: apiOf(run, now), scope: of.Scope}
}

// listFor is how long the list of ad accounts and roles is good for. Apple holds every call
// to the role itself, so an old list only words a refusal.
const listFor = 5 * time.Minute

// accounts are the ad accounts that the API user reaches, with its roles in each. again reads
// them anew.
func (a *api) accounts(ctx context.Context, again bool) ([]account, error) {
	var kept struct {
		Accounts []account `json:"accounts"`
		Read     time.Time `json:"read"`
	}
	if !again {
		if there, err := a.run.Recall(ctx, "accounts", &kept); err == nil && there && a.now.Sub(kept.Read) < listFor {
			return kept.Accounts, nil
		}
	}
	var answer struct {
		Result struct {
			ACLs []struct {
				AdAccount struct {
					ID    text   `json:"id"`
					Name  string `json:"name"`
					OrgID text   `json:"orgId"`
				} `json:"adAccount"`
				Roles []string `json:"roles"`
			} `json:"acls"`
		} `json:"result"`
	}
	if err := a.get(ctx, "/v1/acls", "", &answer); err != nil {
		return nil, err
	}
	kept.Accounts, kept.Read = []account{}, a.now
	for _, one := range answer.Result.ACLs {
		of := one.AdAccount
		kept.Accounts = append(kept.Accounts, account{ID: string(of.ID), Name: inLine(of.Name, 60), Org: string(of.OrgID), Roles: one.Roles})
	}
	a.remember(ctx, "accounts", kept)
	return kept.Accounts, nil
}

// enter places a call of op in the ad account that the agent names, or in its only one. It
// refuses what no role of the API user's may do there.
func (d *desk) enter(ctx context.Context, op apple.Operation, named string) error {
	if op.OfAll() {
		if named != "" {
			return refuse("%s is about the whole organization, so it takes no account.", op.ID)
		}
		return d.enterAll(ctx, op)
	}
	if named == "" && len(d.scope) == 1 {
		named = d.scope[0]
	}
	switch {
	case named == "":
		return refuse("Name the ad account in account. Yours are %s.", strings.Join(d.scope, ", "))
	case !slices.Contains(d.scope, named):
		return refuse("The ad account %s is not one of yours, which are %s. An administrator gives you another on the connection's Agents tab.",
			named, strings.Join(d.scope, ", "))
	}
	for _, again := range []bool{false, true} {
		all, err := d.accounts(ctx, again)
		if err != nil {
			return told(err)
		}
		if i := slices.IndexFunc(all, func(a account) bool { return a.ID == named }); i >= 0 {
			d.at, d.roles = all[i], all[i].Roles
			return d.may(op)
		}
	}
	return &module.Refused{Said: "The company's API user has no access to the ad account " + named + ".",
		Remedy: "Ask a person to give it some in Apple Ads, under " + users, URL: home}
}

// enterAll is a call that is about the organization. THE ROLES IT IS HELD TO ARE THOSE IN THE
// AGENT'S OWN AD ACCOUNTS: one that the API user has in another is nothing to this agent.
func (d *desk) enterAll(ctx context.Context, op apple.Operation) error {
	all, err := d.accounts(ctx, false)
	if err != nil {
		return told(err)
	}
	for _, a := range all {
		if slices.Contains(d.scope, a.ID) {
			d.roles = append(d.roles, a.Roles...)
		}
	}
	return d.may(op)
}

func (d *desk) may(op apple.Operation) error {
	if op.Permits(d.roles) {
		return nil
	}
	slices.Sort(d.roles)
	return &module.Refused{Said: "The company's API user has the role " + cmp.Or(strings.Join(slices.Compact(d.roles), ", "), "of nobody") +
		" there, and " + op.ID + " takes " + strings.Join(op.Roles, " or ") + ".",
		Remedy: "Ask a person to give it another role in Apple Ads, under " + users, URL: home}
}

// owner is what a thing says of the ad account that it is in.
type owner struct {
	AdAccountID text `json:"adAccountId"`

	// AdAccountIDs are those that a budget order is for.
	AdAccountIDs []text `json:"adAccountIds"`

	// AdAccount is the one that an entry of the user's list is about.
	AdAccount struct {
		ID text `json:"id"`
	} `json:"adAccount"`
}

// errElsewhere is something of an ad account that the call is not made in. APPLE DOES NOT SAY
// THAT IT HOLDS A REQUEST TO THE ACCOUNT NAMED BESIDE IT, so every answer is held to it here.
var errElsewhere = errors.New("it is in another ad account")

// owns is an error for what is not in the ad account of the call, or is for one that the
// agent does not have.
func (d *desk) owns(o owner) error {
	if id := string(o.AdAccountID); id != "" && id != d.at.ID && (d.at.ID != "" || !slices.Contains(d.scope, id)) {
		return errElsewhere
	}
	for _, id := range o.AdAccountIDs {
		if !slices.Contains(d.scope, string(id)) {
			return errElsewhere
		}
	}
	if id := string(o.AdAccount.ID); id != "" && !slices.Contains(d.scope, id) {
		return errElsewhere
	}
	return nil
}

// look is the thing at path as it is now, which has to be in the ad account of the call. It
// is read once in a run.
func (d *desk) look(ctx context.Context, path string) (map[string]any, error) {
	return d.looks.do(path, func() (map[string]any, error) {
		in := d.at.ID
		if strings.HasPrefix(path, "/v1/shared-budgets/") {
			in = "" // a budget order is the organization's
		}
		var answer struct {
			Result json.RawMessage `json:"result"`
		}
		if err := d.get(ctx, path, in, &answer); err != nil {
			return nil, err
		}
		thing, err := object(answer.Result)
		if err != nil {
			return nil, err
		}
		if thing == nil {
			return nil, &fault{op: "GET " + path, status: http.StatusNotFound, outcome: module.OutcomeGone, said: "there is nothing there"}
		}
		var of owner
		if err := json.Unmarshal(answer.Result, &of); err != nil {
			return nil, err
		}
		return thing, d.owns(of)
	})
}

// object is a JSON object with its numbers as Apple wrote them, and nil for a null.
func object(from json.RawMessage) (thing map[string]any, err error) {
	if len(from) == 0 {
		return nil, nil
	}
	d := json.NewDecoder(strings.NewReader(string(from)))
	d.UseNumber()
	err = d.Decode(&thing)
	return thing, err
}

// once makes each read of a run a single time, however many ask for it.
type once[K comparable, V any] struct {
	mu  sync.Mutex
	all map[K]func() (V, error)
}

func (o *once[K, V]) do(key K, read func() (V, error)) (V, error) {
	o.mu.Lock()
	if o.all == nil {
		o.all = map[K]func() (V, error){}
	}
	answer, asked := o.all[key]
	if !asked {
		answer = sync.OnceValues(read)
		o.all[key] = answer
	}
	o.mu.Unlock()
	return answer()
}

// abreast is how many reads go out side by side.
const abreast = 6

// each does something with every one of n, a few side by side, and is the first error in
// their order. One that fails keeps the ones not yet begun from being done.
func each(n int, do func(i int) error) error {
	errs := make([]error, n)
	next := make(chan int)
	stop := make(chan struct{})
	var stops sync.Once
	var all sync.WaitGroup
	for range min(n, abreast) {
		all.Go(func() {
			for i := range next {
				if errs[i] = do(i); errs[i] != nil {
					stops.Do(func() { close(stop) })
				}
			}
		})
	}
feed:
	for i := range n {
		select {
		case next <- i:
		case <-stop:
			break feed
		}
	}
	close(next)
	all.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
