package cloud

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// maxProjects is the most projects that the atlas reads: each takes a request of its own.
const maxProjects = 1000

func projectKey(project string) string { return "google_cloud/" + module.KeySegment(project) }

// projectsPart is every project that the provisioner can read, with what the APIs that are on
// there say that it is used for. Those say nothing of storage, which is on in every project, so
// a bucket does, where the atlas has an account that may search for one.
func projectsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	g := googleOf(run, q.Question)
	var out module.AtlasAnswer
	all, err := g.atlasProjects(ctx)
	if err != nil {
		return out, err
	}
	type read struct {
		does   []string
		closed bool // to some of what says it
	}
	uses, err := each(all, func(p project) (read, error) {
		on, no := g.services(ctx, p.ID)
		if answered(no, module.OutcomeForbidden, module.OutcomeGone) {
			return read{closed: true}, nil
		}
		if no != nil {
			return read{}, no
		}
		var r read
		for _, api := range on {
			r.does = append(r.does, usedFor(api))
		}
		if q.Company.On("atlas_read") && p.ID != g.identity {
			found, _, wrong := g.search(ctx, searchURL(p.ID)+"?"+searching(bucketType).Encode()+"&pageSize=1")
			switch _, said := asFault(wrong); {
			case wrong == nil && len(found) > 0:
				r.does = append(r.does, "object_storage")
			case said && !unsettled(wrong):
				r.closed = true // the part that lists them says why
			case wrong != nil:
				return r, wrong
			}
		}
		return r, nil
	})
	if err != nil {
		return out, g.signingIn(err)
	}
	for i, p := range all {
		e := module.Entry{At: "projects[" + p.ID + "]", Kind: "vendor_account", Key: projectKey(p.ID),
			Says: map[string]string{"account_ref": p.ID, "account_name": cmp.Or(strings.TrimSpace(p.Name), p.ID)}}
		if p.ID == g.identity {
			e.Key = "" // the account that the connection is to
		} else {
			e.Says["name"] = cmp.Or(strings.TrimSpace(p.Name), p.ID)
		}
		out.Entries = append(out.Entries, e)
		if uses[i].closed {
			// WHAT IT IS USED FOR IS NOT ALL KNOWN, which is not nothing: the atlas keeps what it has.
			out.Unread = append(out.Unread, module.Target{Kind: e.Kind, Key: e.Key})
		}
		for _, one := range tidy(uses[i].does) {
			if one != "" {
				out.Entries = append(out.Entries, module.Entry{At: e.At + ".services", Kind: e.Kind, Key: e.Key, Says: map[string]string{"capability": one}})
			}
		}
	}
	return out, nil
}

func (g google) atlasProjects(ctx context.Context) ([]project, error) {
	all, err := g.activeProjects(ctx)
	if err != nil {
		return nil, g.signingIn(err)
	}
	if len(all) > maxProjects {
		return nil, module.TooMany(maxProjects)
	}
	return all, nil
}

// usedFor is what an API that is on says that its project is used for. ONLY ONE THAT SOMEBODY
// TURNED ON SAYS ANYTHING: a new project has storage, BigQuery, logging and monitoring already.
func usedFor(api string) string {
	switch strings.TrimSuffix(api, ".googleapis.com") {
	case "compute", "run", "container", "cloudfunctions", "appengine", "batch":
		return "compute"
	case "sqladmin", "spanner", "firestore", "redis", "memcache", "alloydb", "bigtableadmin":
		return "database"
	case "dns":
		return "dns"
	case "aiplatform", "generativelanguage":
		return "model_api"
	case "cloudbuild", "clouddeploy":
		return "ci"
	case "sourcerepo", "securesourcemanager":
		return "code_hosting"
	case "identitytoolkit", "iap":
		return "identity"
	}
	return ""
}

const bucketType = "storage.googleapis.com/Bucket"

// kinds is what each type of resource is on the atlas, with the engine of a store whose type
// says it. CLOUD SQL'S IS IN ITS CONFIGURATION, which nobody reads.
var kinds = map[string]struct{ kind, engine string }{
	"compute.googleapis.com/Instance":        {kind: "host"},
	"sqladmin.googleapis.com/Instance":       {kind: "datastore"},
	"redis.googleapis.com/Instance":          {kind: "datastore", engine: "redis"},
	"alloydb.googleapis.com/Cluster":         {kind: "datastore", engine: "postgres"},
	"spanner.googleapis.com/Instance":        {kind: "datastore", engine: "other"},
	"run.googleapis.com/Service":             {kind: "workload"},
	"cloudfunctions.googleapis.com/Function": {kind: "workload"},
	bucketType:                               {kind: "bucket"},
	"pubsub.googleapis.com/Topic":            {kind: "queue"},
}

// resource is one that a search found. NOTHING ELSE OF THE ANSWER IS ASKED FOR: without a mask
// Google adds labels and descriptions, and can add a whole configuration, which for a function
// is its environment.
type resource struct {
	Name     string `json:"name"`
	Type     string `json:"assetType"`
	Shown    string `json:"displayName"`
	Location string `json:"location"`
	State    string `json:"state"`
	More     struct {
		Internal []string `json:"internalIPs"`
		External []string `json:"externalIPs"`
	} `json:"additionalAttributes"`
}

const mask = "name,assetType,displayName,location,state,additionalAttributes"

func searchURL(project string) string { return resourcesAPI + project + ":searchAllResources" }

// searching is what a search asks for: resources of these types, and no more of each than kept.
func searching(types ...string) url.Values {
	return url.Values{"assetTypes": types, "readMask": {mask}}
}

// search is a page of what a project has, and where the next one begins.
func (g google) search(ctx context.Context, address string) ([]resource, string, error) {
	var got struct {
		Results []resource `json:"results"`
		Next    string     `json:"nextPageToken"`
	}
	err := g.ask(ctx, "atlas", http.MethodGet, address, nil, &got)
	return got.Results, got.Next, err
}

// resourcesPart is what each project runs, searched as an account that may do nothing else.
func resourcesPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	g := googleOf(run, q.Question)
	var out module.AtlasAnswer
	if !q.Company.On("atlas_read") {
		return out, &module.Refused{Said: "Nobody turned **See more in the atlas** on.", Remedy: "Turn it on in the connection's settings and run the setup script again"}
	}
	all, err := g.atlasProjects(ctx)
	if err != nil {
		return out, err
	}
	all = slices.DeleteFunc(all, func(p project) bool { return p.ID == g.identity })
	type read struct {
		found  []resource
		closed bool
	}
	found, err := each(all, func(p project) (read, error) {
		var r read
		no := pages(searchURL(p.ID), searching(slices.Sorted(keysOf(kinds))...), 500, func(address string) (string, error) {
			found, next, wrong := g.search(ctx, address)
			r.found = append(r.found, found...)
			return next, wrong
		})
		if f, ok := asFault(no); ok && !slices.Contains(f.reasons, "SERVICE_DISABLED") && answered(no, module.OutcomeForbidden, module.OutcomeGone) {
			return read{closed: true}, nil
		}
		return r, no
	})
	if f, ok := asFault(err); ok && !unsettled(err) {
		if f.exchange {
			return out, g.signingIn(err)
		}
		return out, &module.Refused{Said: "The atlas's account " + g.email("crewlet-atlas") + " can't search yet: " + f.told(), Remedy: scriptAgain, URL: page("serviceaccounts", g.identity)}
	}
	if err != nil {
		return out, err
	}
	for i, p := range all {
		if found[i].closed {
			// Its resources are named by nothing here, so all that the atlas has of them stays.
			out.More = true
			continue
		}
		out.Entries = append(out.Entries, entriesOf(p, found[i].found)...)
	}
	return out, nil
}

func entriesOf(p project, found []resource) []module.Entry {
	var out []module.Entry
	account := module.Target{Kind: "vendor_account", Key: projectKey(p.ID)}
	slices.SortFunc(found, func(x, y resource) int { return cmp.Compare(x.Name, y.Name) })
	for _, r := range found {
		is, known := kinds[r.Type]
		if !known || strings.EqualFold(r.State, "DELETING") {
			continue
		}
		id := r.Name[strings.LastIndexByte(r.Name, '/')+1:]
		if id == "" {
			continue
		}
		at := "projects[" + p.ID + "].resources[" + r.Type + "]"
		where := strings.ToLower(strings.TrimSpace(r.Location))
		e := module.Entry{At: at, Kind: is.kind, Key: projectKey(p.ID) + "/" + module.KeySegment(cmp.Or(where, "global")) + "/" + module.KeySegment(id),
			Says: map[string]string{"name": cmp.Or(strings.TrimSpace(r.Shown), id)}, Relates: []module.Relation{{As: "belongs_to", To: account}}}
		switch is.kind {
		case "bucket":
			// A BUCKET'S NAME IS THE WHOLE WORLD'S, so that alone is its key.
			e.Key = "google_cloud/gcs/" + module.KeySegment(id)
		case "workload":
			e.Relates[0].As = "runs_on"
		}
		if in := regionOf(where); in != "" && is.kind != "workload" { // which has no such fact
			e.Says["region"] = in
		}
		if is.engine != "" {
			e.Says["engine"] = is.engine
		}
		out = append(out, e)
		if is.kind == "host" {
			for _, address := range slices.Concat(r.More.Internal, r.More.External) {
				out = append(out, module.Entry{At: at + ".additionalAttributes", Kind: e.Kind, Key: e.Key, Says: map[string]string{"address": address}})
			}
		}
	}
	return out
}

// regionOf is the region that a place is in: europe-west1 for the zone europe-west1-b, and none
// for what is everywhere.
func regionOf(where string) string {
	if where == "global" {
		return ""
	}
	if parts := strings.Split(where, "-"); len(parts) == 3 && len(parts[2]) == 1 {
		return parts[0] + "-" + parts[1]
	}
	return where
}
