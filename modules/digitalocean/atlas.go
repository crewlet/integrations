package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// ours is the account that the connection is to, whose key the engine has.
var ours = module.Target{Kind: "vendor_account"}

func rel(as, kind, key string) module.Relation {
	return module.Relation{As: as, To: module.Target{Kind: kind, Key: key}}
}

// atlas is DigitalOcean's API as the atlas's token, once that has proven to change nothing.
func atlas(ctx context.Context, run *module.Run, q module.Question) (api, team, error) {
	do := api{run.HTTP("atlas")}
	if !q.Company.Has("atlas_token") {
		return do, team{}, &module.Refused{Said: "There is no token for the atlas."}
	}
	var before proven
	if there, err := run.Recall(ctx, "atlas", &before); err == nil && there && q.Now.Sub(before.At) < lasts {
		return do, before.Team, nil
	}
	reads, err := proveAtlas(ctx, run, q)
	if f, ok := errors.AsType[*flaw](err); ok {
		return do, reads, f.refusal()
	}
	return do, reads, err
}

// reading is what a listing that failed comes to: a person's to see to where the token lacks
// the scope for it.
func reading(err error, what, scope string) error {
	switch {
	case came(err, module.OutcomeRefused):
		return &module.Refused{Said: "DigitalOcean did not accept the atlas's token.", Remedy: "Make a new one for the atlas, and paste it", URL: newToken}
	case came(err, module.OutcomeForbidden):
		return &module.Refused{Said: "The atlas's token lacks " + scope + ", so " + what + " are not read.",
			Remedy: "Nobody can add a scope to a token: make another one with " + scope + " as well, and paste it", URL: newToken}
	}
	return fmt.Errorf("reading %s: %w", what, err)
}

// part is one listing of the atlas: what a person calls it, and the scope it needs.
func part[T any](what, scope string, list func(context.Context, api) ([]T, error), entries func(T) []module.Entry) module.AtlasPart {
	return func(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
		do, _, err := atlas(ctx, run, q.Question)
		if err != nil {
			return nil, err
		}
		rows, err := list(ctx, do)
		if err != nil {
			return nil, reading(err, what, scope)
		}
		all := []module.Entry{}
		for _, row := range rows {
			all = append(all, entries(row)...)
		}
		return all, nil
	}
}

func teamPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	_, reads, err := atlas(ctx, run, q.Question)
	if err != nil {
		return nil, err
	}
	return []module.Entry{{At: "account.team", Kind: ours.Kind, Says: map[string]string{"account_name": reads.Name}}}, nil
}

// region is one as DigitalOcean writes it: its slug alone, or an object that has it.
type region string

func (r *region) UnmarshalJSON(raw []byte) error {
	var slug string
	if json.Unmarshal(raw, &slug) == nil {
		*r = region(slug)
		return nil
	}
	var whole struct {
		Slug string `json:"slug"`
	}
	err := json.Unmarshal(raw, &whole)
	*r = region(whole.Slug)
	return err
}

// host is a server, and every address it answers on: an entry says one of a fact, so each
// address is an entry of its own.
func host(at, key, name string, in region, addresses ...string) []module.Entry {
	all := []module.Entry{{At: at, Kind: "host", Key: key, Says: map[string]string{"name": name, "region": string(in)},
		Relates: []module.Relation{{As: "belongs_to", To: ours}}}}
	for _, a := range addresses {
		if ip, err := netip.ParseAddr(a); err == nil {
			all = append(all, module.Entry{At: at, Kind: "host", Key: key, Says: map[string]string{"address": ip.String()}})
		}
	}
	return all
}

type droplet struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Region   region `json:"region"`
	Networks struct {
		V4 []address `json:"v4"`
		V6 []address `json:"v6"`
	} `json:"networks"`
}

type address struct {
	IP string `json:"ip_address"`
}

func (d droplet) key() string { return "digitalocean/droplet/" + strconv.FormatInt(d.ID, 10) }

func (d droplet) addresses() []string {
	var all []string
	for _, a := range slices.Concat(d.Networks.V4, d.Networks.V6) {
		all = append(all, a.IP)
	}
	return all
}

func listDroplets(ctx context.Context, do api) ([]droplet, error) {
	return list[droplet](ctx, do, "/v2/droplets", "droplets", nil, aPage)
}

var dropletsPart = part("the Droplets", "droplet:read", listDroplets, func(d droplet) []module.Entry {
	return host("droplets["+strconv.FormatInt(d.ID, 10)+"]", d.key(), d.Name, d.Region, d.addresses()...)
})

type cluster struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Region region `json:"region"`
}

// A cluster's endpoint and its credentials are in the same answer, and are not read.
var clustersPart = part("the Kubernetes clusters", "kubernetes:read", func(ctx context.Context, do api) ([]cluster, error) {
	return list[cluster](ctx, do, "/v2/kubernetes/clusters", "kubernetes_clusters", nil, aPage)
}, func(c cluster) []module.Entry {
	return host("kubernetes_clusters["+c.ID+"]", "digitalocean/kubernetes/"+c.ID, c.Name, c.Region)
})

type balancer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Region region `json:"region"`
	IP     string `json:"ip"`
	IPv6   string `json:"ipv6"`
}

func (b balancer) key() string { return "digitalocean/load-balancer/" + b.ID }

func listBalancers(ctx context.Context, do api) ([]balancer, error) {
	return list[balancer](ctx, do, "/v2/load_balancers", "load_balancers", nil, aPage)
}

var balancersPart = part("the load balancers", "load_balancer:read", listBalancers, func(b balancer) []module.Entry {
	return host("load_balancers["+b.ID+"]", b.key(), b.Name, b.Region, b.IP, b.IPv6)
})

// database is a managed database. Its answer has the connection and the passwords as well,
// which are not read.
type database struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Engine  string `json:"engine"`
	Version string `json:"version"`
	Region  region `json:"region"`
}

func (d database) target() module.Target {
	kind := "datastore"
	if d.Engine == "kafka" {
		kind = "queue"
	}
	return module.Target{Kind: kind, Key: "digitalocean/database/" + d.ID}
}

// engine is the atlas's word for what it runs.
func (d database) engine() string {
	switch e := strings.TrimPrefix(d.Engine, "advanced_"); e {
	case "pg":
		return "postgres"
	case "mysql", "redis", "valkey", "mongodb", "kafka", "opensearch":
		return e
	}
	return "other"
}

func listDatabases(ctx context.Context, do api) ([]database, error) {
	return list[database](ctx, do, "/v2/databases", "databases", nil, aPage)
}

var databasesPart = part("the databases", "database:read", listDatabases, func(d database) []module.Entry {
	is := d.target()
	return []module.Entry{{At: "databases[" + d.ID + "]", Kind: is.Kind, Key: is.Key,
		Says:    map[string]string{"name": d.Name, "engine": d.engine(), "engine_version": d.Version, "region": string(d.Region)},
		Relates: []module.Relation{{As: "belongs_to", To: ours}, {As: "runs_on", To: ours}}}}
})

// bucketsPart are the Spaces buckets that the team's projects hold. DigitalOcean lists
// buckets to a Spaces key alone, which nobody gives the atlas.
var bucketsPart = part("the projects", "project:read", func(ctx context.Context, do api) ([]string, error) {
	projects, err := list[struct {
		ID string `json:"id"`
	}](ctx, do, "/v2/projects", "projects", nil, aPage)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, p := range projects {
		held, err := list[struct {
			URN string `json:"urn"`
		}](ctx, do, "/v2/projects/"+url.PathEscape(p.ID)+"/resources", "resources", nil, aPage)
		if err != nil {
			return nil, err
		}
		for _, r := range held {
			if name, is := strings.CutPrefix(r.URN, "do:space:"); is && name != "" {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}, func(name string) []module.Entry {
	return []module.Entry{{At: "spaces[" + name + "]", Kind: "bucket", Key: "digitalocean/space/" + module.KeySegment(name),
		Says: map[string]string{"name": name}, Relates: []module.Relation{{As: "belongs_to", To: ours}}}}
})
