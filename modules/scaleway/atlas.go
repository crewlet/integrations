package main

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Where each product is, in Scaleway's own codes. One that the Organization can't use answers
// 404, which is nothing there.
var (
	regions       = []string{"fr-par", "nl-ams", "pl-waw"}
	serverZones   = []string{"fr-par-1", "fr-par-2", "fr-par-3", "nl-ams-1", "nl-ams-2", "nl-ams-3", "pl-waw-1", "pl-waw-2", "pl-waw-3", "it-mil-1"}
	balancerZones = []string{"fr-par-1", "fr-par-2", "nl-ams-1", "nl-ams-2", "nl-ams-3", "pl-waw-1", "pl-waw-2", "pl-waw-3"}
	redisZones    = []string{"fr-par-1", "fr-par-2", "nl-ams-1", "nl-ams-2", "pl-waw-1", "pl-waw-2"}
)

func rel(as, kind, key string) module.Relation {
	return module.Relation{As: as, To: module.Target{Kind: kind, Key: key}}
}

// projectAt is a project as the account it is on the atlas. The default project has the id of
// the Organization, which is the account that the connection is to.
func (a api) projectAt(id string) module.Target {
	if id == a.org {
		return module.Target{Kind: "vendor_account"}
	}
	return module.Target{Kind: "vendor_account", Key: "scaleway/" + id}
}

// cannot is what a listing that failed comes to, where the key's application lacks the set for
// it.
func cannot(err error, what, set string) error {
	if came(err, module.OutcomeForbidden) {
		return &module.Refused{Said: "The company's API key lacks " + set + ", so " + what + " are not read.",
			Remedy: "Give its application " + set + " on all current and future projects", URL: policiesPage}
	}
	return reading(err, what, set)
}

// across is what a product has in each of these regions or zones.
func across[T any](places []string, list func(place string) ([]T, error)) ([]T, error) {
	var all []T
	for _, place := range places {
		got, err := list(place)
		if err != nil && !came(err, module.OutcomeGone) {
			return nil, err
		}
		all = append(all, got...)
	}
	return all, nil
}

// product is one listing of the atlas: what a person calls it, the set it needs, and what the
// company does with a project that has some of it. The first of a row's entries is the thing
// itself, and any other says one more fact of it.
func product[T any](set, does string, list func(context.Context, api) ([]T, error), entries func(T) (of []module.Entry, project string)) module.AtlasPart {
	return func(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
		a := apiOf(run, q.Question)
		rows, err := list(ctx, a)
		if err != nil {
			return nil, cannot(err, "the "+shown(set), set)
		}
		all, seen := []module.Entry{}, map[string]bool{}
		for _, row := range rows {
			of, project := entries(row)
			if project != "" {
				e, at := &of[0], a.projectAt(project)
				if e.Kind != "host" {
					e.Relates = append(e.Relates, module.Relation{As: "runs_on", To: at})
				}
				if e.Kind != "workload" { // which belongs to no account on the atlas
					e.Relates = append(e.Relates, module.Relation{As: "belongs_to", To: at})
				}
				if !seen[project] {
					seen[project] = true
					all = append(all, doing(e.At, at, does))
				}
			}
			all = append(all, of...)
		}
		return all, nil
	}
}

// doing says what an account is used for. It does not say that there is one: the projects do.
func doing(at string, account module.Target, does string) module.Entry {
	return module.Entry{At: at, Kind: account.Kind, Key: account.Key, Named: true, Says: map[string]string{"capability": does}}
}

// projectsPart are the Organization's projects, each an account of its own.
func projectsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	a := apiOf(run, q.Question)
	projects, err := a.projects(ctx)
	if err != nil {
		return nil, reading(err, "the Organization's projects", "ProjectReadOnly")
	}
	all := []module.Entry{}
	for _, p := range projects {
		if at := a.projectAt(p.ID); at.Key != "" { // the other one is there already
			all = append(all, module.Entry{At: "projects[" + p.ID + "]", Kind: at.Kind, Key: at.Key,
				Says: map[string]string{"account_ref": p.ID, "account_name": p.Name, "name": p.Name}})
		}
	}
	return all, nil
}

type address struct {
	IP string `json:"address"`
}

// server is an Instance. What it was started with is in the same answer, and is not read.
type server struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Project string    `json:"project"`
	Zone    string    `json:"zone"`
	Public  []address `json:"public_ips"`
	First   *address  `json:"public_ip"`
	Private string    `json:"private_ip"`
}

func (s server) key() string { return "scaleway/instances/" + s.ID }

func (s server) public() []string {
	var all []string
	for _, ip := range s.Public {
		all = append(all, ip.IP)
	}
	if s.First != nil {
		all = append(all, s.First.IP)
	}
	return tidy(all)
}

// listServers is every Instance. ITS PAGES ARE UNLIKE THE OTHERS': it calls their size
// per_page and counts in a header, so the last is the first that is not full.
func listServers(ctx context.Context, a api) ([]server, error) {
	return across(serverZones, func(zone string) ([]server, error) {
		var all []server
		path := "/instance/v1/zones/" + zone + "/servers"
		for page := 1; page <= maxPages; page++ {
			var got struct {
				Servers []server `json:"servers"`
			}
			q := url.Values{"organization": {a.org}, "page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(aPage)}}
			if err := a.do(ctx, http.MethodGet, path, q, nil, &got); err != nil {
				return nil, err
			}
			if all = append(all, got.Servers...); len(got.Servers) < aPage {
				return all, nil
			}
		}
		return nil, unending(path)
	})
}

// balancer is a Load Balancer.
type balancer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project_id"`
	Zone    string `json:"zone"`
	IPs     []struct {
		IP string `json:"ip_address"`
	} `json:"ip"`
}

func (b balancer) key() string { return "scaleway/load-balancers/" + b.ID }

func (b balancer) public() []string {
	var all []string
	for _, ip := range b.IPs {
		all = append(all, ip.IP)
	}
	return tidy(all)
}

func listBalancers(ctx context.Context, a api) ([]balancer, error) {
	return across(balancerZones, func(zone string) ([]balancer, error) {
		return list[balancer](ctx, a, "/lb/v1/zones/"+zone+"/lbs", "lbs", a.ours())
	})
}

// host is a server, and every address it answers on: an entry says one of a fact, so each
// address is an entry of its own.
func host(at, key, name, in string, addresses ...string) []module.Entry {
	all := []module.Entry{{At: at, Kind: "host", Key: key, Says: map[string]string{"name": name, "region": in}}}
	for _, a := range addresses {
		if ip, err := netip.ParseAddr(a); err == nil {
			all = append(all, module.Entry{At: at, Kind: "host", Key: key, Says: map[string]string{"address": ip.String()}})
		}
	}
	return all
}

var serversPart = product("InstancesReadOnly", "compute", listServers, func(s server) ([]module.Entry, string) {
	return host("servers["+s.ID+"]", s.key(), s.Name, s.Zone, append(s.public(), s.Private)...), s.Project
})

var balancersPart = product("LoadBalancersReadOnly", "compute", listBalancers, func(b balancer) ([]module.Entry, string) {
	return host("lbs["+b.ID+"]", b.key(), b.Name, b.Zone, b.public()...), b.Project
})

// thing is what every other product's listing has of each.
type thing struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project_id"`
	Region  string `json:"region"`
	Zone    string `json:"zone"`
	Engine  string `json:"engine"`
	Version string `json:"version"`
}

// things lists a product that is in each of these places. in is region or zone.
func things(product, in string, places []string, what string) func(context.Context, api) ([]thing, error) {
	return func(ctx context.Context, a api) ([]thing, error) {
		return across(places, func(place string) ([]thing, error) {
			return list[thing](ctx, a, "/"+product+"/"+in+"s/"+place+"/"+what, what, a.ours())
		})
	}
}

var clustersPart = product("KubernetesReadOnly", "compute", things("k8s/v1", "region", regions, "clusters"), func(c thing) ([]module.Entry, string) {
	return host("clusters["+c.ID+"]", "scaleway/kubernetes/"+c.ID, c.Name, c.Region), c.Project
})

// A database's address and its users are in the same answer, and are not read.
var databasesPart = product("RelationalDatabasesReadOnly", "database", things("rdb/v1", "region", regions, "instances"), func(d thing) ([]module.Entry, string) {
	engine, version := engineOf(d.Engine)
	return []module.Entry{{At: "instances[" + d.ID + "]", Kind: "datastore", Key: "scaleway/databases/" + d.ID,
		Says: map[string]string{"name": d.Name, "region": d.Region, "engine": engine, "engine_version": version}}}, d.Project
})

// engineOf is what Scaleway writes as one, such as PostgreSQL-15, in the atlas's words.
func engineOf(said string) (engine, version string) {
	name, version, _ := strings.Cut(strings.ToLower(said), "-")
	switch name {
	case "postgresql":
		return "postgres", version
	case "mysql":
		return "mysql", version
	case "":
		return "", ""
	}
	return "other", ""
}

var redisPart = product("RedisReadOnly", "database", things("redis/v1", "zone", redisZones, "clusters"), func(c thing) ([]module.Entry, string) {
	return []module.Entry{{At: "clusters[" + c.ID + "]", Kind: "datastore", Key: "scaleway/redis/" + c.ID,
		Says: map[string]string{"name": c.Name, "region": c.Zone, "engine": "redis", "engine_version": c.Version}}}, c.Project
})

// serverless is a container or a function, in the project of its namespace. What it is started
// with, its secrets among that, is in the same answer, and is not read.
type serverless struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Namespace string `json:"namespace_id"`
	project   string
}

func serverlessPart(set, what string) module.AtlasPart {
	return product(set, "compute", func(ctx context.Context, a api) ([]serverless, error) {
		namespaces, err := things(what+"/v1beta1", "region", regions, "namespaces")(ctx, a)
		if err != nil {
			return nil, err
		}
		in := map[string]string{}
		for _, n := range namespaces {
			in[n.ID] = n.Project
		}
		all, err := across(regions, func(region string) ([]serverless, error) {
			return list[serverless](ctx, a, "/"+what+"/v1beta1/regions/"+region+"/"+what, what, a.ours())
		})
		for i := range all {
			all[i].project = in[all[i].Namespace]
		}
		return all, err
	}, func(s serverless) ([]module.Entry, string) {
		return []module.Entry{{At: what + "[" + s.ID + "]", Kind: "workload", Key: "scaleway/" + what + "/" + s.ID, Says: map[string]string{"name": s.Name}}}, s.project
	})
}

var (
	containersPart = serverlessPart("ContainersReadOnly", "containers")
	functionsPart  = serverlessPart("FunctionsReadOnly", "functions")
)
