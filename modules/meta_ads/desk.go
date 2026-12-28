package main

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

// desk is what one agent has at Meta for one run: its ad accounts, and the one that its call is
// made in.
type desk struct {
	*api
	scope []string

	// portfolio says that the agent may work on what no ad account owns.
	portfolio bool

	// at is the ad account of the call, as act_ and its digits. It is empty until the call is
	// placed, and for one about the business portfolio.
	at string

	// title is what all of the call does, where its first request does not say it.
	title string

	of     once[string, account]
	looks  once[string, map[string]any]
	owners once[string, string]
	uses   once[string, []string]

	mu    sync.Mutex
	known map[string]string // the ad account of each thing, as this node remembers it
	more  bool              // it has some that are not remembered yet
}

func deskOf(run *module.Run, q module.Question, of module.Caller) *desk {
	d := &desk{api: apiOf(run, q), scope: of.Scope, portfolio: of.Settings.On("business_resources")}
	if of.As == module.AsOwn {
		d.agent = of.Handle
	}
	return d
}

var (
	digits       = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9]{1,24}$`) })
	accountShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^act_[0-9]{1,20}$`) })
	idShape      = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9._~:-]{1,128}$`) })
	graphID      = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9]{1,24}(_[0-9]{1,24})?$`) })
	paramShape   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`) })
)

// isID reports whether v can stand in a path. One of dots alone would be a step in it.
func isID(v string) bool { return idShape().MatchString(v) && strings.Trim(v, ".") != "" }

// accountID is an ad account's ID with act_ before it, and empty for what is none.
func accountID(v string) string {
	if v = "act_" + strings.TrimPrefix(strings.TrimSpace(v), "act_"); accountShape().MatchString(v) {
		return v
	}
	return ""
}

// mine is the ad account that the agent names, or its only one.
func (d *desk) mine(named string) (string, error) {
	if named == "" {
		if len(d.scope) != 1 {
			return "", refuse("Name the ad account in account. Yours are %s.", strings.Join(d.scope, ", "))
		}
		return d.scope[0], nil
	}
	id := accountID(named)
	if id == "" {
		return "", refuse("%q is no ad account, which is act_ and its digits.", inLine(named, 40))
	}
	return id, d.within(id)
}

// within is an error for an ad account that the agent does not have.
func (d *desk) within(id string) error {
	if slices.Contains(d.scope, id) {
		return nil
	}
	return refuse("The ad account %s is not one of yours, which are %s. An administrator gives you another on the connection's Agents tab.",
		inLine(id, 40), strings.Join(d.scope, ", "))
}

// enter is the ad account that all of the call is made in from here on.
func (d *desk) enter(id string) error {
	if err := d.within(id); err != nil {
		return err
	}
	if d.at != "" && d.at != id {
		return refuse("The call is about %s and %s. Make one for each ad account.", d.at, id)
	}
	d.at, d.about = id, id
	return nil
}

// place finds where the call is made: in the ad account that its path names, in that of the thing
// that its path names, or about the business portfolio.
func (d *desk) place(ctx context.Context, c *call, named string) error {
	if named != "" {
		if _, err := d.mine(named); err != nil {
			return err
		}
	}
	switch {
	case c.op.OfAccount():
		in, err := d.mine(firstOf(c.id, named))
		if err != nil {
			return err
		}
		c.id = strings.TrimPrefix(in, "act_")
		if err = d.enter(in); err != nil {
			return err
		}
	case c.op.OfThing():
		in, err := d.owner(ctx, c.id)
		if errors.Is(err, errNobodys) {
			return refuse("Meta names no ad account for %s, so nobody can tell whether it is in one of yours.", c.id)
		}
		if err != nil {
			return told(err)
		}
		if err = d.enter(in); err != nil {
			return err
		}
	case !d.portfolio:
		return refuse("%s is about what no ad account owns, and you have no access to that. An administrator gives it on the connection's Agents tab, under What no ad account owns.", c.op.ID)
	case d.at != "":
		return refuse("The call is about %s and about what no ad account owns. Make one for each.", d.at)
	case named != "":
		return refuse("%s is about what no ad account owns, so it takes no account.", c.op.ID)
	}
	if in := accountID(named); named != "" && in != d.at {
		return refuse("What the call is about is in %s, and not in %s.", d.at, in)
	}
	return nil
}

func firstOf(all ...string) string {
	for _, one := range all {
		if strings.TrimSpace(one) != "" {
			return one
		}
	}
	return ""
}

// errNobodys is a thing that says of no ad account that it is in it.
var errNobodys = errors.New("it is in no ad account")

// mostKnown is how many things are remembered with their ad account. What is remembered may have
// 64 KiB.
const mostKnown = 1200

// owner is the ad account that a thing is in. IT IS READ FROM THE THING ITSELF, and never from a
// list, which can go across ad accounts. A thing never moves to another one, so it is remembered.
func (d *desk) owner(ctx context.Context, id string) (string, error) {
	return d.owners.do(id, func() (string, error) {
		d.mu.Lock()
		if d.known == nil {
			d.known = map[string]string{}
			if _, err := d.run.Recall(ctx, "owners", &d.known); err != nil || d.known == nil {
				d.known = map[string]string{}
			}
		}
		in, there := d.known[id]
		d.mu.Unlock()
		if there {
			return in, nil
		}
		thing, err := d.look(ctx, id, "account_id")
		if f, ok := errors.AsType[*fault](err); ok && f.code == codeWrong {
			return "", errNobodys
		}
		if err != nil {
			return "", err
		}
		if in = accountID(scalar(thing["account_id"])); in == "" {
			return "", errNobodys
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if len(d.known) >= mostKnown {
			clear(d.known)
		}
		d.known[id], d.more = in, true
		return in, nil
	})
}

// leave remembers what the run has found out. Every run ends with it.
func (d *desk) leave(ctx context.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.more {
		d.remember(ctx, "owners", d.known)
	}
}

// look reads these fields of a thing as they are now. It is read once in a run.
func (d *desk) look(ctx context.Context, id string, fields ...string) (map[string]any, error) {
	wanted := strings.Join(fields, ",")
	return d.looks.do(id+"?"+wanted, func() (map[string]any, error) {
		as, err := d.as(ctx, meta.Read, []string{"ads_read"})
		if err != nil {
			return nil, err
		}
		thing := map[string]any{}
		return thing, d.into(ctx, as, http.MethodGet, at(id), params{"fields": wanted}, &thing)
	})
}

// account is what an ad account says of itself.
type account struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	Zone     string `json:"timezone_name"`
	Status   int    `json:"account_status"`
	Disabled int    `json:"disable_reason"`
	Spent    text   `json:"amount_spent"`
	Cap      text   `json:"spend_cap"`
	Least    text   `json:"min_daily_budget"`
}

const accountFields = "id,name,currency,timezone_name,account_status,disable_reason,amount_spent,spend_cap,min_daily_budget"

func (a account) String() string {
	if a.Name == "" {
		return "the ad account " + a.ID
	}
	return inLine(a.Name, 60) + " (" + a.ID + ")"
}

// statuses are Meta's account_status in words, and serving those in which it shows ads.
var (
	statuses = map[int]string{1: "active", 2: "disabled", 3: "unsettled, with a balance to pay", 7: "in a review of its risk",
		8: "about to be settled", 9: "in its grace period", 100: "about to be closed", 101: "closed"}
	serving = []int{1, 9}

	reasons = map[int]string{1: "Meta's advertising policies", 2: "a review of intellectual property", 3: "a risk with the payment",
		4: "a gray account that was shut down", 5: "a review of its ads", 6: "business integrity", 7: "closed for good",
		8: "a reseller's account that nobody uses", 9: "nobody uses it"}
)

func (a account) state() string {
	is, known := statuses[a.Status]
	if !known {
		is = "in the state " + strings.TrimSpace(scalarOf(a.Status)) + " at Meta"
	}
	if why := reasons[a.Disabled]; why != "" {
		is += ": " + why
	}
	return is
}

// details reads the ad account that the call is made in, as it is now.
func (d *desk) details(ctx context.Context) (account, error) { return d.accountOf(ctx, d.at) }

func (d *desk) accountOf(ctx context.Context, id string) (account, error) {
	return d.of.do(id, func() (account, error) {
		as, err := d.as(ctx, meta.Read, []string{"ads_read"})
		if err != nil {
			return account{}, err
		}
		var of account
		if err = d.into(ctx, as, http.MethodGet, at(id), params{"fields": accountFields}, &of); err != nil {
			return account{}, err
		}
		if of.ID != id {
			return account{}, refuse("Meta answered about the ad account %s, and not about %s.", inLine(of.ID, 40), id)
		}
		return of, nil
	})
}

// reached is what a system user was assigned when somebody last looked.
type reached struct {
	Accounts []account `json:"accounts"`
	Read     time.Time `json:"read"`
}

// reach are the ad accounts that the system user is assigned. again reads them anew.
func (a *api) reach(ctx context.Context, again bool) ([]account, error) {
	var kept reached
	if !again {
		if there, err := a.run.Recall(ctx, a.of("accounts"), &kept); err == nil && there && a.now.Sub(kept.Read) < reachFor {
			return kept.Accounts, nil
		}
	}
	kept.Accounts, kept.Read = []account{}, a.now
	if _, err := every(ctx, a, at("me", "adaccounts"), params{"fields": accountFields, "limit": 100}, mostReach, func(one account) (bool, error) {
		kept.Accounts = append(kept.Accounts, one)
		return true, nil
	}); err != nil {
		return nil, err
	}
	a.remember(ctx, a.of("accounts"), kept)
	return kept.Accounts, nil
}

const (
	// reachFor is how long that list is good for. It says what an agent can choose, and Meta
	// holds every call to it.
	reachFor = 10 * time.Minute

	// mostReach is how many pages of it are read: 4,000 ad accounts.
	mostReach = 40
)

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

// merged is a thing with some of its fields set. Meta takes each of them whole.
func merged(was map[string]any, sets params) map[string]any {
	out := maps.Clone(was)
	if out == nil {
		out = map[string]any{}
	}
	maps.Copy(out, sets)
	return out
}
