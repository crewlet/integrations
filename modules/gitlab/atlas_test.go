package main

import (
	"net/http"
	"strings"
	"testing"
)

// running is a stand-in whose projects run something, and with what is never to leave it.
func running(t *testing.T) *gitlab {
	g := newGitLab(t)
	g.projects = append(g.projects,
		row{"id": 13, "name": "Old", "path_with_namespace": "acme/old", "default_branch": "main", "archived": true, "runners_token": "secret"},
		row{"id": 14, "name": "New", "path_with_namespace": "acme/new", "empty_repo": true})
	g.lists = map[string][]row{
		"/projects/11/pipelines": {{"id": 5, "status": "failed", "user": row{"username": "secret"}}},
		"/projects/12/pipelines": {},
		"/projects/11/environments": {
			{"id": 31, "name": "review/a", "tier": "development"},
			{"id": 32, "name": "live", "tier": "production", "external_url": "https://ana:secret@shop.example.com/start?key=secret#secret"},
		},
		"/projects/12/environments": {},
	}
	return g
}

// deployed answers the read of one environment, which is no listing.
type deployed struct{ *gitlab }

func (d deployed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/v4/projects/11/environments/31":
		say(w, row{"id": 31, "last_deployment": nil})
	case "/api/v4/projects/11/environments/32":
		say(w, row{"id": 32, "last_deployment": row{"status": "success", "user": row{"name": "secret"}}})
	default:
		d.gitlab.ServeHTTP(w, r)
	}
}

const (
	groupIs = `{"kind":"vendor_account","key":"gitlab/https-gitlab-example-com-acme"}`
	shopIs  = `{"kind":"repository","key":"gitlab.example.com/acme/shop"}`
)

// TestWhatTheAtlasShows, and that nothing else of what GitLab answers leaves the program.
func TestWhatTheAtlasShows(t *testing.T) {
	belongs := `"relates":[{"as":"belongs_to","to":` + groupIs + `}]}`
	builds := `"relates":[{"as":"built_from","to":` + shopIs + `},{"as":"belongs_to","to":` + groupIs + `}]}`
	for part, want := range map[string]string{
		"group": `[{"at":"group","kind":"vendor_account","key":"gitlab/https-gitlab-example-com-acme","says":{"account_name":"Acme","account_ref":"acme"}}]`,
		"projects": `[{"at":"projects[11]","kind":"repository","key":"gitlab.example.com/acme/shop","says":{"default_branch":"main","name":"Shop","status":"active","visibility":"private"},` + belongs + `,` +
			`{"at":"projects[12]","kind":"repository","key":"gitlab.example.com/acme/web/site","says":{"default_branch":"main","name":"Site","status":"active","visibility":"public"},` + belongs + `,` +
			`{"at":"projects[13]","kind":"repository","key":"gitlab.example.com/acme/old","says":{"default_branch":"main","name":"Old","status":"archived"},` + belongs + `,` +
			`{"at":"projects[14]","kind":"repository","key":"gitlab.example.com/acme/new","says":{"name":"New","status":"active"},` + belongs + `]`,
		"pipelines": `[{"at":"projects[11].pipelines","kind":"pipeline","key":"gitlab.example.com/acme/shop#pipeline","says":{"last_result":"failed","name":"Shop pipeline"},` + builds + `,` +
			`{"at":"projects[11].environments[32]","kind":"pipeline","key":"gitlab.example.com/acme/shop#environment:live","says":{"environment":"production","last_result":"passed","name":"live"},` + builds + `,` +
			`{"at":"projects[11].environments[32].external_url","kind":"endpoint","key":"https://shop.example.com/start","named":true,"relates":[{"as":"deployed_by","to":{"kind":"pipeline","key":"gitlab.example.com/acme/shop#environment:live"}}]},` +
			`{"at":"projects[11].environments[31]","kind":"pipeline","key":"gitlab.example.com/acme/shop#environment:review~2fa","says":{"environment":"development","name":"review/a"},` + builds + `]`,
	} {
		t.Run(part, func(t *testing.T) {
			entries, err := connected(t, deployed{running(t)}).Atlas(part)
			if err != nil {
				t.Fatal(err)
			}
			same(t, part, entries, want)
			if strings.Contains(told(t, entries), "secret") {
				t.Error("something that is nobody's business leaves the program")
			}
		})
	}
}

// TestAPartThatGitLabRefuses says so. What refuses one project alone leaves the others.
func TestAPartThatGitLabRefuses(t *testing.T) {
	g := running(t)
	g.deny["GET /groups/1/projects"] = http.StatusForbidden
	_, err := connected(t, g).Atlas("projects")
	if no := refusal(t, err); !strings.HasPrefix(no.Said, "GitLab did not show @ana the group's projects") {
		t.Errorf("the listing refused is told as %+v", no)
	}

	g = running(t)
	g.deny["GET /projects/11/environments"] = http.StatusForbidden
	entries, err := connected(t, g).Atlas("pipelines")
	if err != nil || len(entries) != 1 {
		t.Errorf("one project's environments refused leaves %+v (%v)", entries, err)
	}
	g.deny["GET /projects/11/environments"] = http.StatusBadGateway
	if _, err := connected(t, g).Atlas("pipelines"); err == nil {
		t.Error("a listing that failed is read as if it were empty")
	}
}
