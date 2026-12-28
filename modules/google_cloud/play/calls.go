package play

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// holder is what an agent's calls are held to.
type holder struct {
	level string
	apps  []string // the agent's

	// What the company has said of itself in the form.
	companys, developers, buckets []string
}

func held(q module.Question, a module.Caller) holder {
	return holder{level: a.Level, apps: a.Scope, companys: q.Company.List("apps"), developers: q.Company.List("developer_accounts"), buckets: q.Company.List("reports_buckets")}
}

// own are the parameters that Crewlet sets by itself, or that would sign a call as somebody else.
var own = []string{"alt", "uploadType", "uploadProtocol", "accessToken", "oauthToken", "key", "callback"}

// asked is the call that an agent asks a tool for, held to what the agent may reach.
func (h holder) asked(a growth.Asked, tool string) (*growth.Call, string, error) {
	op, _ := catalog.Find(a.Operation)
	if staged(op) {
		for _, one := range a.Path {
			if strings.HasPrefix(strings.TrimSpace(one), "editId=") {
				return nil, "", growth.Refuse("Leave editId out. Crewlet opens each edit by itself.")
			}
		}
		a.Path = append(slices.Clone(a.Path), "editId="+noEdit)
	}
	call, err := catalog.Call(a, tool, h.level)
	return h.made(call, err)
}

// made holds a call to what the agent may reach, before anything of it is sent. The second value is
// what it is made in: an app, developers/ and an account's ID, or empty for none.
//
// EVERY APP THAT THE CALL NAMES HAS TO BE THE AGENT'S, in its address and wherever a packageName
// stands in its body: access to an app is given to a user in either.
func (h holder) made(call *growth.Call, err error) (*growth.Call, string, error) {
	if err != nil {
		return nil, "", err
	}
	for name := range call.Query {
		if slices.Contains(own, growth.LowerCamel(name)) {
			return nil, "", growth.Refuse("Leave %s out. Crewlet sets it by itself.", name)
		}
	}
	if call.Op.Upload {
		call.Query.Set("uploadType", "media")
	}
	if store := call.Path["appStorePackageName"]; store != "" {
		// The apps that such a store hosts are its own, and are not in Google Play.
		return call, store, h.app(store)
	}
	in := ""
	for _, name := range appIn {
		if v := call.Path[name]; v != "" {
			in = v
			if err = h.app(v); err != nil {
				return nil, "", err
			}
		}
	}
	if id := call.Path["developersId"]; id != "" {
		in = "developers/" + id
		if !slices.Contains(h.developers, id) {
			return nil, "", growth.Refuse("The developer account %s is not one that the company names under Developer accounts, in the settings of Google Play.", id)
		}
		if err = h.all("Who may do what in a developer account reaches every app of it"); err != nil {
			return nil, "", err
		}
		if app := call.Path["grantsId"]; app != "" {
			if err = h.app(app); err != nil {
				return nil, "", err
			}
		}
	}
	if bucket := call.Path["bucket"]; bucket != "" {
		if !slices.Contains(h.buckets, bucket) {
			return nil, "", growth.Refuse("%s is not one of the buckets that the company names under Reports buckets, in the settings of Google Play.", growth.Line(bucket, 80))
		}
		if object := call.Path["object"]; object != "" {
			if err = h.object(object); err != nil {
				return nil, "", err
			}
		}
	}
	for _, app := range packages(call.Body) {
		if err = h.app(app); err != nil {
			return nil, "", err
		}
	}
	return call, in, nil
}

// app refuses one that is not the agent's.
func (h holder) app(name string) error {
	switch {
	case len(h.apps) == 0:
		return growth.Refuse("You have no app at Google Play yet. An administrator gives you some on the Agents tab.")
	case !slices.Contains(h.apps, name):
		return growth.Refuse("%s is not one of your apps, which are %s.", growth.Line(name, 160), growth.Line(strings.Join(h.apps, ", "), 600))
	}
	return nil
}

// all refuses an agent that does not have every app that the company names, for what reaches all of
// them.
func (h holder) all(what string) error {
	if len(h.companys) == 0 {
		return growth.Refuse("%s. So a person first names the company's apps in the settings of Google Play.", what)
	}
	for _, app := range h.companys {
		if !slices.Contains(h.apps, app) {
			return growth.Refuse("%s, and %s is not one of yours.", what, app)
		}
	}
	return nil
}

// packages are the apps that a body names, wherever it does.
func packages(v any) []string {
	var out []string
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			out = append(out, packages(one)...)
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			if growth.LowerCamel(name) == "packageName" {
				out = append(out, fmt.Sprint(v[name]))
				continue
			}
			out = append(out, packages(v[name])...)
		}
	}
	return out
}
