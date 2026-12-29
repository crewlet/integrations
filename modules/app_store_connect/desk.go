package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// ref is a resource as Apple names it.
type ref struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func (r ref) String() string { return r.Type + " " + r.ID }

// refs are the resources of a document's data, which is one of them, a list or null.
type refs []ref

func (r *refs) UnmarshalJSON(text []byte) error {
	*r = nil
	if len(text) > 0 && text[0] == '[' {
		return json.Unmarshal(text, (*[]ref)(r))
	}
	var one *ref
	if err := json.Unmarshal(text, &one); err != nil {
		return err
	}
	if one != nil && one.Type != "" {
		*r = refs{*one}
	}
	return nil
}

// desk is what one agent has of the team, for one run: its key, and the apps that every
// call is held to.
type desk struct {
	*api
	scope []string // the agent's apps
	team  bool     // whether it may work on what no app owns
	roles []string // those its key can have, as the last look at it said; none where nobody knows

	listing sync.Mutex
	listed  []app
	late    bool // whether listed was read in this run

	reads  once[ref, *ref]        // the ways up
	states once[string, element]  // what the call changes, and what holds it
	world  once[string, []string] // Apple's territories, under one key
	found  *found
}

func deskOf(ctx context.Context, run *module.Run, of module.Caller, now time.Time) *desk {
	d := &desk{api: apiOf(run, of.Settings.Text("key_id"), now), scope: of.Scope, team: of.Settings.On("team_resources"), found: &found{}}
	if _, err := run.Recall(ctx, "roles/"+d.key, &d.roles); err != nil {
		d.roles = nil
	}
	_, _ = run.Recall(ctx, "found/"+d.key, d.found) // what is not there is looked for again
	return d
}

// done keeps what the run learnt for the next one.
func (d *desk) done(ctx context.Context) {
	if d.found.fresh() {
		d.remember(ctx, "found/"+d.key, d.found)
	}
	d.spent(ctx)
}

// listFor is how long a list of the team's apps is good for.
const listFor = 10 * time.Minute

// all is every app of the team. again reads the list anew, unless this run has done so.
func (d *desk) all(ctx context.Context, again bool) ([]app, error) {
	d.listing.Lock()
	defer d.listing.Unlock()
	if d.late || d.listed != nil && !again {
		return d.listed, nil
	}
	var kept struct {
		Apps []app     `json:"apps"`
		Read time.Time `json:"read"`
	}
	if !again {
		if there, err := d.run.Recall(ctx, "apps/"+d.key, &kept); err == nil && there && d.now.Sub(kept.Read) < listFor {
			d.listed = kept.Apps
			return d.listed, nil
		}
	}
	apps, err := d.apps(ctx)
	if err != nil {
		return nil, err
	}
	d.listed, d.late = apps, true
	kept.Apps, kept.Read = apps, d.now
	d.remember(ctx, "apps/"+d.key, kept)
	return apps, nil
}

// mine is the app of that ID, one of the agent's in the team of its key.
func (d *desk) mine(ctx context.Context, id string) (app, error) {
	if !slices.Contains(d.scope, id) {
		return app{}, refuse("The app %s is not one of yours, which are %s. An administrator gives you another on the "+
			"connection's Agents tab.", id, strings.Join(d.scope, ", "))
	}
	for _, again := range []bool{false, true} {
		all, err := d.all(ctx, again)
		if err != nil {
			return app{}, told(err)
		}
		if i := slices.IndexFunc(all, func(a app) bool { return a.ID == id }); i >= 0 {
			return all[i], nil
		}
	}
	return app{}, refuse("The app %s is not in the team of your key.", id)
}

// everything reports whether the agent's apps are all of the team's.
func (d *desk) everything(ctx context.Context) (bool, error) {
	all, err := d.all(ctx, false)
	if err != nil {
		return false, told(err)
	}
	return !slices.ContainsFunc(all, func(a app) bool { return !slices.Contains(d.scope, a.ID) }), nil
}

// may refuses an operation that no role of the key's may call. Where nobody knows the role,
// Apple says.
func (d *desk) may(op apple.Operation) error {
	needs := rolesOf(op)
	if len(needs) == 0 {
		return refuse("At Apple, only the Account Holder or an Admin can make %s, and no agent has such a key. "+
			"Ask a person to do it in App Store Connect.", op.ID)
	}
	if len(d.roles) == 0 || slices.ContainsFunc(d.roles, op.Permits) {
		return nil
	}
	return refuse("Your key has the role %s, and %s takes %s. Ask an administrator for a key with that role.",
		names(d.roles, " or "), op.ID, names(needs, " or "))
}

// rolesOf are the roles that an agent's key can have and that may call op.
func rolesOf(op apple.Operation) []string {
	var out []string
	for _, r := range apple.KeyRoles {
		if r != apple.RoleAdmin && op.Permits(r) {
			out = append(out, r)
		}
	}
	return out
}

// names are roles as App Store Connect calls them.
func names(roles []string, last string) string {
	out := make([]string, len(roles))
	for i, r := range roles {
		out[i] = apple.RoleName(r)
	}
	return listed(out, last)
}

// listed is a list in words, with last before its last one.
func listed(all []string, last string) string {
	if n := len(all); n > 1 {
		return strings.Join(all[:n-1], ", ") + last + all[n-1]
	}
	return strings.Join(all, "")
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

// found is the app of each resource that took a search to place, newest last. What Apple
// says the app of in one read is not here.
type found struct {
	mu  sync.Mutex
	new bool
	of  map[ref]string
	in  []ref
}

// mostFound is how much of the memory the list may take, within the 64 KiB of one value.
const mostFound = 60 << 10

func (f *found) get(r ref) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	app, there := f.of[r]
	return app, there
}

// put notes that r is in app. A resource never moves to another one.
func (f *found) put(r ref, app string) {
	if _, up := apple.Topology().Upward[r.Type]; up || app == "" || r.ID == "" || !apple.Topology().Owned[r.Type] {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.of == nil {
		f.of = map[ref]string{}
	}
	if _, there := f.of[r]; there {
		return
	}
	f.of[r], f.in, f.new = app, append(f.in, r), true
}

func (f *found) fresh() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.new
}

// MarshalJSON writes the newest as [type, ID, app], as many as there is room for.
func (f *found) MarshalJSON() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	size, first := 2, len(f.in)
	for first > 0 {
		r := f.in[first-1]
		size += len(r.Type) + len(r.ID) + len(f.of[r]) + len(`["","",""],`)
		if size > mostFound {
			break
		}
		first--
	}
	out := make([][3]string, 0, len(f.in)-first)
	for _, r := range f.in[first:] {
		out = append(out, [3]string{r.Type, r.ID, f.of[r]})
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads what MarshalJSON writes.
func (f *found) UnmarshalJSON(text []byte) error {
	var all [][3]string
	if err := json.Unmarshal(text, &all); err != nil {
		return err
	}
	f.of, f.in, f.new = map[ref]string{}, nil, false
	for _, one := range all {
		r := ref{one[0], one[1]}
		f.of[r], f.in = one[2], append(f.in, r)
	}
	return nil
}
