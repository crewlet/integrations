package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// A person creates an agent's app and installs it, each on a trip to GitHub and back. GitHub
// makes the app of a manifest that their browser hands it, and tells its key once, for the
// code that they come back with.

// manifest is an app as it is to be.
type manifest struct {
	Name        string `json:"name"`
	URL         string `json:"url"` // of what the app belongs to, which has to be there
	Description string `json:"description"`
	Public      bool   `json:"public"`

	// Permissions are what the agent is to have. Adding one later takes the app's owner and
	// then an owner of the organization.
	Permissions levels `json:"default_permissions"`

	// Back is where GitHub sends the person once there is an app, and Installed once it is
	// installed, or that is changed (Updated).
	Back      string `json:"redirect_url"`
	Installed string `json:"setup_url"`
	Updated   bool   `json:"setup_on_update"`

	Hook   *delivery `json:"hook_attributes,omitempty"`
	Events []string  `json:"default_events,omitempty"`
}

type delivery struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// trip is where the person goes.
func trip(ctx context.Context, run *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
	a, err := appOf(ctx, run, q.Question, q.Agent.Agent)
	if err != nil {
		return module.TripAnswer{}, err
	}
	state := "?" + url.Values{"state": {q.State}}.Encode()
	if q.Trip == "install" {
		if a == nil {
			return module.TripAnswer{}, &module.Refused{Said: q.Agent.Name + " has no GitHub App.", Remedy: "Create it first"}
		}
		return module.TripAnswer{Open: a.page("installations") + state}, nil
	}
	if a != nil {
		return module.TripAnswer{}, &module.Refused{Said: q.Agent.Name + " has the app " + a.Slug + " already.", Remedy: "Check the agent again", URL: a.page("installations")}
	}
	org := q.Company.Text("org")
	m := manifest{
		Name: appName(org, q.Agent.Name), URL: "https://crewlet.ai", Description: "Crewlet agent " + q.Agent.Name + ", acting as itself on GitHub.",
		Permissions: levels{"metadata": module.Read}, Back: q.Back, Installed: q.Back, Updated: true,
	}
	for _, p := range given {
		if level := q.Agent.Permissions[p.name]; level != "" {
			m.Permissions[p.name] = level
			m.Events = append(m.Events, p.events...)
		}
	}
	if m.Hook = deliveryTo(q.Question, q.Webhook); m.Hook == nil {
		m.Events = nil
	}
	text, err := json.Marshal(m)
	return module.TripAnswer{Send: &module.Form{
		URL: settingsAt(q.Question, "apps/new") + state, Fields: map[string]string{"manifest": string(text)},
	}}, err
}

// nameMost is how many characters GitHub takes for an app's name.
const nameMost = 34

// appName is what the app is called on GitHub, where no two apps share a name: so the
// organization's comes first. One that is too long is cut, the organization's down to four
// letters and then the agent's, and ends in what tells it from another that is cut alike.
func appName(org, agent string) string {
	whole := org + " " + agent
	first, last := []rune(org), []rune(" "+agent)
	if len(first)+len(last) <= nameMost {
		return whole
	}
	sum := sha256.Sum256([]byte(whole))
	tag := " " + hex.EncodeToString(sum[:3])
	room := nameMost - len(tag)
	first = first[:max(room-len(last), min(4, len(first)))]
	last = last[:min(room-len(first), len(last))]
	return strings.TrimSpace(string(first)+string(last)) + tag
}

// deliveryTo is the app's webhook, and nil where GitHub can't reach Crewlet at this address:
// it takes no app with a webhook that it can't reach, nor one with events and no webhook.
//
// github.com sends from the internet, and a server of the company's own from inside its
// network.
func deliveryTo(q module.Question, address string) *delivery {
	to, err := url.Parse(address)
	if err != nil || to.Scheme != "https" && to.Scheme != "http" {
		return nil
	}
	of, err := url.Parse(q.Company.Text("url"))
	if err != nil || !reaches(strings.EqualFold(of.Hostname(), "github.com"), strings.TrimSuffix(strings.ToLower(to.Hostname()), ".")) {
		return nil
	}
	return &delivery{URL: address, Active: true}
}

// insideOnly are what the names of machines inside a network end in, which no resolver on the
// internet answers.
var insideOnly = []string{".local", ".internal", ".lan", ".home.arpa"}

func reaches(fromInternet bool, host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if !fromInternet {
			return !ip.IsLoopback() && !ip.IsUnspecified()
		}
		carriers := netip.MustParsePrefix("100.64.0.0/10")
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !carriers.Contains(ip)
	}
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	return !fromInternet || strings.Contains(host, ".") && !slices.ContainsFunc(insideOnly, func(end string) bool { return strings.HasSuffix(host, end) })
}

// back sees to what the person brings from GitHub.
func back(ctx context.Context, run *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
	if q.Trip == "create" {
		if err := take(ctx, run, q); err != nil {
			return module.TripBackAnswer{}, err
		}
		return module.TripBackAnswer{Then: "install"}, nil
	}
	a, err := appOf(ctx, run, q.Question, q.Agent.Agent)
	switch {
	case err != nil:
		return module.TripBackAnswer{}, err
	case a == nil:
		return module.TripBackAnswer{}, &module.Refused{Said: q.Agent.Name + " has no GitHub App.", Remedy: "Create it first"}
	case a.at == nil:
		// THE ADDRESS THEY COME WITH NAMES AN INSTALLATION, and anybody can write one there.
		// So the app is asked, and it knows of none.
		return module.TripBackAnswer{}, &module.Refused{
			Said:   "The app " + a.Slug + " is not installed in " + q.Company.Text("org") + " yet.",
			Remedy: "Have an owner of " + q.Company.Text("org") + " install it", URL: a.page("installations"),
		}
	}
	return module.TripBackAnswer{}, a.remember(ctx)
}

// take gets the app that the person has just created: GitHub hands it over once, for a code
// that lasts an hour.
func take(ctx context.Context, run *module.Run, q module.TripBackQuestion) error {
	apps := settingsAt(q.Question, "apps")
	code := q.Query["code"]
	if code == "" {
		return &module.Refused{Said: "GitHub handed over no new app.", Remedy: "Create it again", URL: apps}
	}
	ctx, _ = module.Keep(ctx, "agent.private_key", "pem")
	ctx, _ = module.Keep(ctx, "agent.app_id", "id")
	ctx, kept := module.Keep(ctx, "agent.slug", "slug")
	var made registration
	err := apiOf(run, q.Question, module.Nobody).do(ctx, http.MethodPost, "/app-manifests/"+url.PathEscape(code)+"/conversions", nil, nil, &made)
	if f, ok := errors.AsType[*fault](err); ok && (f.outcome == module.OutcomeGone || f.outcome == module.OutcomeWrong) {
		return &module.Refused{
			Said:   said("GitHub no longer hands over the app that was created", f),
			Remedy: "Look for it among the organization's apps, delete it there, and create it again", URL: apps,
		}
	}
	if err != nil {
		return err
	}
	if err := kept.Err(); err != nil {
		return &module.Refused{
			Said:   "Crewlet could not keep the key of the new app " + made.Slug + ", and GitHub tells it once: " + err.Error() + ".",
			Remedy: "Delete the app at GitHub, then create it again", URL: settingsAt(q.Question, appPath(made.Slug, "advanced")),
		}
	}
	if org := q.Company.Text("org"); !strings.EqualFold(made.Owner.Login, org) {
		return &module.Refused{
			Said:   "The app " + made.Slug + " belongs to " + made.Owner.Login + ", so it can't be installed in " + org + ".",
			Remedy: "Delete it at GitHub, then create it again for " + org, URL: pageAt(q.Question, "/apps/"+url.PathEscape(made.Slug)),
		}
	}
	return nil
}
