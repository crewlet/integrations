package play

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

type obj = growthtest.Obj

// The company has two apps and a developer account. The third app is somebody else's.
const (
	shop   = "com.example.shop"
	games  = "com.example.games"
	theirs = "com.example.theirs"

	account = "1234567890"
	files   = "pubsite_prod_1"

	applications = "androidpublisher.googleapis.com/androidpublisher/v3/applications/"
)

// things are what an app has, each by its address below the app or its edit.
type things map[string]obj

func (t things) copied() things {
	text, _ := json.Marshal(t)
	var out things
	_ = json.Unmarshal(text, &out)
	return out
}

// edit is one of an app: what the app has once that is committed.
type edit struct {
	email, app string
	has        things
	gone       bool
}

// play is Google Play. An account sees an app where Rights has it.
type play struct {
	*growthtest.Google
	apps    map[string]things
	edits   map[string]*edit
	objects map[string]string // of the bucket
	page    int               // how many of them Google lists at once, where that is not all
	rows    []any             // of any vitals

	in     map[string]string             // the developer account that an app is in, by the app
	users  map[string]map[string]*member // of a developer account, by email
	admins map[string]bool               // the developer accounts whose users [growthtest.Person] manages

	reviewing bool         // Google is reviewing changes of the apps
	no        string       // why it takes no edit
	commits   []url.Values // how each edit was committed
	done      []string     // what was asked for outside of an edit, with its query
	meddles   func()       // happens before the next call in an edit, once

	made int
}

// company is Acme, whose reader sees both of its apps.
func company(t *testing.T) (*moduletest.Engine, *play) {
	t.Helper()
	e, g := growthtest.New(t, "..", "google_play", Program())
	p := &play{Google: g, edits: map[string]*edit{}, objects: map[string]string{}, apps: map[string]things{shop: {}, games: {}, theirs: {}}}
	g.Product = p.answer
	maps.Copy(e.Given, module.Values{"reader_id": "1", "looker_token": "reader-token", "bucket_token": "reader-token"})
	for _, app := range []string{shop, games} {
		g.Gives(growthtest.Reader, app, "sees")
	}
	return e, p
}

// working is Acme with Ada on it, whose account a person has invited for these apps.
func working(t *testing.T, level string, apps ...string) (*moduletest.Engine, *play) {
	t.Helper()
	e, g := company(t)
	e.Agents["ada"] = &moduletest.Agent{Given: growthtest.Tokens("ada", asAgent, asQuality), Access: module.Access{Level: level, Scope: apps}}
	did, err := e.Change("ada", "create")
	if err != nil || len(did) == 0 {
		t.Fatalf("Ada is set up with %+v, %v", did, err)
	}
	for _, app := range apps {
		g.Gives(did[0].Name, app, "sees")
	}
	g.Forget()
	return e, g
}

func (p *play) answer(email, at string, r *http.Request, body obj) (int, any) {
	switch r.URL.Host {
	case "storage.googleapis.com":
		return p.stored(email, r)
	case "playdeveloperreporting.googleapis.com":
		return p.reported(email, r)
	}
	upload := strings.HasPrefix(r.URL.Path, "/upload/")
	path, is := strings.CutPrefix(strings.TrimPrefix(r.URL.Path, "/upload"), "/androidpublisher/v3/")
	if !is {
		p.T.Errorf("Google Play has no %s", at)
	}
	if at, is := strings.CutPrefix(path, "developers/"); is && email == growthtest.Person {
		return p.managed(at, r, body)
	}
	path, is = strings.CutPrefix(path, "applications/")
	if !is {
		p.done = append(p.done, r.Method+" "+path+"?"+r.URL.RawQuery)
		return 200, obj{}
	}
	app, rest, _ := strings.Cut(path, "/")
	switch {
	case p.apps[app] == nil:
		return growthtest.Fault(404, "No application was found for the given package name.")
	case p.Rights[email][app] == "":
		return growthtest.Fault(403, "The caller does not have permission")
	case rest == "edits":
		for _, one := range p.edits {
			one.gone = one.gone || one.email == email && one.app == app
		}
		p.made++
		id := fmt.Sprintf("edit-%d", p.made)
		p.edits[id] = &edit{email: email, app: app, has: p.apps[app].copied()}
		return 200, obj{"id": id, "expiryTimeSeconds": "1798500000"}
	}
	if of, in := strings.CutPrefix(rest, "edits/"); in {
		id, of, _ := strings.Cut(of, "/")
		id, verb, _ := strings.Cut(id, ":")
		return p.inEdit(email, app, id, verb, of, r, body, p.Files[at], upload)
	}
	if r.Method != http.MethodGet {
		p.done = append(p.done, r.Method+" "+rest+"?"+r.URL.RawQuery)
	}
	return p.does(p.apps[app], rest, r, body, p.Files[at], upload)
}

func (p *play) inEdit(email, app, id, verb, at string, r *http.Request, body obj, file []byte, upload bool) (int, any) {
	if meddles := p.meddles; at != "" && meddles != nil {
		p.meddles = nil
		meddles()
	}
	e := p.edits[id]
	if e == nil || e.gone || e.email != email || e.app != app {
		return growthtest.Fault(404, "This Edit has been deleted.")
	}
	switch {
	case verb == "commit":
		p.commits = append(p.commits, r.URL.Query())
		if p.reviewing && r.URL.Query().Get("changesInReviewBehavior") != "CANCEL_IN_REVIEW_AND_SUBMIT" {
			return growthtest.Fault(400, "Changes are already in review.")
		}
		if p.no != "" {
			return growthtest.Fault(400, p.no)
		}
		p.commit(app, e.has)
		return 200, obj{"id": id}
	case verb == "validate" && p.no != "":
		return growthtest.Fault(400, p.no)
	case verb == "validate" || at == "" && r.Method == http.MethodGet:
		return 200, obj{"id": id}
	case at == "":
		e.gone = true
		return 200, nil
	}
	return p.does(e.has, at, r, body, file, upload)
}

// commit has an app be like this, which ends every edit of it.
func (p *play) commit(app string, has things) {
	p.apps[app] = has
	for _, one := range p.edits {
		one.gone = one.gone || one.app == app
	}
}

// open are the edits that nobody has thrown away or committed.
func (p *play) open() int {
	n := 0
	for _, one := range p.edits {
		if !one.gone {
			n++
		}
	}
	return n
}

func (p *play) does(in things, at string, r *http.Request, body obj, file []byte, upload bool) (int, any) {
	at, verb, _ := strings.Cut(at, ":")
	parts := strings.Split(at, "/")
	last := parts[len(parts)-1]
	kind := parts[max(0, len(parts)-2)]
	switch {
	case slices.Contains(pictures, last) || slices.Contains(pictures, kind):
		return p.picture(in, at, last, r.Method, file)
	case upload:
		p.made++
		return 200, obj{"versionCode": p.made, "downloadUrl": "https://play.google.com/apps/test/1"}
	case verb == "reply":
		in[at] = obj{"reviewId": last, "comments": []any{obj{"developerComment": obj{"text": body["replyText"]}}}}
		return 200, obj{"result": obj{"replyText": body["replyText"]}}
	case verb != "":
		return 200, obj{}
	}
	was, is := in[at]
	switch r.Method {
	case http.MethodGet:
		if is {
			return 200, was
		}
		list := []any{}
		for _, name := range slices.Sorted(maps.Keys(in)) {
			if below, is := strings.CutPrefix(name, at+"/"); is && !strings.Contains(below, "/") {
				list = append(list, in[name])
			}
		}
		if len(list) > 0 || slices.Contains([]string{"tracks", "listings", "reviews", "deviceTierConfigs"}, last) {
			return 200, obj{last: list}
		}
		return growthtest.Fault(404, "Not found.")
	case http.MethodPatch:
		if !is {
			return growthtest.Fault(404, "There is none to patch.")
		}
		maps.Copy(was, body)
	case http.MethodPut:
		in[at] = body
	case http.MethodDelete:
		delete(in, at)
	}
	return 200, in[at]
}

// picture is a call about a listing's pictures. Google's address of one is never the same twice.
func (p *play) picture(in things, at, last, method string, file []byte) (int, any) {
	all := func(at string) []any { list, _ := in[at]["images"].([]any); return list }
	switch {
	case !slices.Contains(pictures, last): // the ID of one
		at = strings.TrimSuffix(at, "/"+last)
		in[at] = obj{"images": slices.DeleteFunc(all(at), func(v any) bool { return v.(obj)["id"] == last })}
	case method == http.MethodDelete:
		delete(in, at)
	case method == http.MethodPost:
		p.made++
		sum := sha256.Sum256(file)
		in[at] = obj{"images": append(all(at), obj{"id": fmt.Sprintf("new-%d", p.made), "sha256": hex.EncodeToString(sum[:])})}
	}
	for _, v := range all(at) {
		p.made++
		v.(obj)["url"] = fmt.Sprintf("https://play-lh.googleusercontent.com/%d", p.made)
	}
	return 200, obj{"images": all(at)}
}

func (p *play) stored(email string, r *http.Request) (int, any) {
	if email != growthtest.Reader {
		return growthtest.Fault(403, email+" does not have storage.objects.list access.")
	}
	name, is := strings.CutPrefix(r.URL.Path, "/storage/v1/b/"+files+"/o/")
	if is {
		text, is := p.objects[name]
		switch {
		case !is:
			return growthtest.Fault(404, "No such object.")
		case r.URL.Query().Get("alt") == "media":
			return 200, text
		}
		return 200, obj{"name": name, "size": fmt.Sprint(len(text))}
	}
	items := []any{}
	for _, name := range slices.Sorted(maps.Keys(p.objects)) {
		q := r.URL.Query()
		after, _ := base64.StdEncoding.DecodeString(q.Get("pageToken"))
		if !strings.HasPrefix(name, q.Get("prefix")) || name < q.Get("startOffset") || name <= string(after) {
			continue
		}
		if p.page > 0 && len(items) == p.page {
			// As at Google, the token is the name of the last one on the page.
			last := items[len(items)-1].(obj)["name"].(string)
			return 200, obj{"items": items, "nextPageToken": base64.StdEncoding.EncodeToString([]byte(last))}
		}
		items = append(items, obj{"name": name, "size": fmt.Sprint(len(p.objects[name])), "updated": "2026-12-01T00:00:00Z"})
	}
	return 200, obj{"items": items}
}

func (p *play) reported(email string, r *http.Request) (int, any) {
	if r.URL.Path == "/v1beta1/apps:search" {
		all := []any{}
		for _, app := range slices.Sorted(maps.Keys(p.Rights[email])) {
			all = append(all, obj{"name": "apps/" + app, "packageName": app, "displayName": "Example " + app[strings.LastIndexByte(app, '.')+1:]})
		}
		return 200, obj{"apps": all}
	}
	app, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1beta1/apps/"), "/")
	if p.Rights[email][app] == "" {
		return growthtest.Fault(403, "The caller does not have permission")
	}
	return 200, obj{"rows": p.rows}
}

// of are the args of a call by a method's ID, with what stands in its address as name=value.
func of(id string, path ...string) map[string]any {
	all := []any{}
	for _, one := range path {
		all = append(all, one)
	}
	return map[string]any{"operation": inPublisher + id, "path": all}
}

// with are args and more of them.
func with(args map[string]any, name string, v any) map[string]any {
	out := maps.Clone(args)
	out[name] = v
	return out
}

func track(name string, releases ...any) obj { return obj{"track": name, "releases": releases} }

func built(status string, codes ...any) obj { return obj{"versionCodes": codes, "status": status} }
