package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// atSite is the product at the company's site, signed as the administrator.
func atSite(run *module.Run, q module.FetchQuestion) api {
	return api{http: run.HTTP("company"), name: catalog[q.Product].title, root: addressOf(q.Base)}
}

// shortened is s with at most this many characters, and a mark where it was cut.
func shortened(s string, most int) string {
	if all := []rune(s); len(all) > most {
		return strings.TrimSpace(string(all[:most])) + " …"
	}
	return s
}

// nobodysProject is what no project's key can be.
const nobodysProject = "-"

// issueLooked is what Jira's events leave out.
type issueLooked struct {
	// Watchers are who watches the issue BUT FOR WHOEVER ACTED. Jira has everybody who files one
	// or comments on it watch it, and an issue that only its own writer watches is nobody's yet:
	// its lead is to hear of it.
	Watchers []string `json:"watchers,omitempty"`

	// Project is the issue's, whose lead hears of what nobody else here does. IT IS
	// [nobodysProject] WHERE THE ASSIGNEE CHANGED THEIR OWN ISSUE: that one is in good hands.
	Project string `json:"project,omitempty"`

	// Changed is what an update changed, a line for each field.
	Changed string `json:"changed,omitempty"`
}

type user struct {
	ID string `json:"accountId"`
}

// issueEvent looks up who watches the issue, and puts into words what was changed.
func issueEvent(ctx context.Context, run *module.Run, q module.FetchQuestion) (module.FetchAnswer, error) {
	var d struct {
		User    user `json:"user"`
		Comment struct {
			By user `json:"updateAuthor"`
		} `json:"comment"`
		Issue struct {
			ID     json.Number `json:"id"`
			Fields struct {
				Assignee user `json:"assignee"`
				Project  struct {
					Key string `json:"key"`
				} `json:"project"`
			} `json:"fields"`
		} `json:"issue"`
		Log struct {
			Items []fieldChange `json:"items"`
		} `json:"changelog"`
	}
	if err := json.Unmarshal(q.Delivery.Body, &d); err != nil {
		return module.FetchAnswer{}, err
	}
	out := issueLooked{Project: d.Issue.Fields.Project.Key, Changed: changesIn(d.Log.Items)}
	actor := cmp.Or(d.User.ID, d.Comment.By.ID)
	if owner := d.Issue.Fields.Assignee.ID; owner != "" && owner == actor {
		out.Project = nobodysProject
	}
	if d.Issue.ID != "" {
		var found struct {
			Watchers []user `json:"watchers"`
		}
		err := atSite(run, q).get(ctx, "/rest/api/2/issue/"+url.PathEscape(d.Issue.ID.String())+"/watchers", &found)
		// A NO LEAVES THE REST AS IT IS: a company can have watching turned off.
		if err != nil && denied(err) == nil {
			return module.FetchAnswer{}, err
		}
		for _, w := range found.Watchers {
			if w.ID != actor {
				out.Watchers = append(out.Watchers, w.ID)
			}
		}
	}
	return module.FetchAnswer{Fetched: out}, nil
}

// fieldChange is one field of an issue that was changed, by its ids and as a person reads it.
type fieldChange struct {
	Field  string `json:"field"`
	From   string `json:"from"`
	To     string `json:"to"`
	Before string `json:"fromString"`
	After  string `json:"toString"`
}

// longFields hold a text, which would be there twice.
var longFields = []string{"description", "environment", "Comment"}

// changesIn is a line for each.
func changesIn(all []fieldChange) string {
	var lines []string
	for _, c := range all {
		before, after := cmp.Or(c.Before, c.From), cmp.Or(c.After, c.To)
		switch {
		case slices.Contains(longFields, c.Field):
			lines = append(lines, c.Field+" was changed")
		case before != "" || after != "":
			lines = append(lines, fmt.Sprintf("%s: %s → %s", c.Field, shortened(cmp.Or(before, "none"), 200), shortened(cmp.Or(after, "none"), 200)))
		}
	}
	return shortened(strings.Join(lines, "\n"), mostTold)
}

// mostTold is how many characters of a text an event has. The rest is there to be read.
const mostTold = 6000

// pageLooked is what Confluence's events leave out: its deliveries have no words.
type pageLooked struct {
	Text     string   `json:"text,omitempty"`
	Mentions []string `json:"mentions,omitempty"`
	Page     string   `json:"page,omitempty"` // that a comment is on: a reply doesn't always say
	On       string   `json:"on,omitempty"`   // the words of the page that a comment is about
}

// wording is a page, a blog post or a comment in one of its versions.
type wording struct {
	Page    string `json:"pageId"`
	Post    string `json:"blogPostId"`
	Version struct {
		Number int `json:"number"`
	} `json:"version"`
	Body  kept `json:"body"`
	About struct {
		On string `json:"inlineOriginalSelection"`
	} `json:"properties"`

	path     string
	blocks   []string
	mentions []string
}

// wordingOf reads the one at that path, today's for version 0.
func wordingOf(ctx context.Context, a api, path string, version int) (wording, error) {
	w := wording{path: path}
	query := "?body-format=storage"
	if version > 0 {
		query += "&version=" + strconv.Itoa(version)
	}
	if err := a.get(ctx, confluenceAPI+path+query, &w); err != nil {
		return w, err
	}
	root, err := parsed(w.Body.Storage.Value)
	if err != nil {
		return w, err
	}
	w.blocks, w.mentions = (&reading{}).blocks(root.children), root.mentions()
	return w, nil
}

// before is the version before w, and one without words where there is none to be read.
func (w wording) before(ctx context.Context, a api) (wording, error) {
	if w.Version.Number < 2 {
		return wording{}, nil
	}
	was, err := wordingOf(ctx, a, w.path, w.Version.Number-1)
	if hidden(err) {
		return wording{}, nil
	}
	return was, err
}

// without are those of all that are not among these.
func without(all, these []string) []string {
	return slices.DeleteFunc(slices.Clone(all), func(s string) bool { return slices.Contains(these, s) })
}

// mentions are the accounts that a text names, each once.
func (e *element) mentions() (out []string) {
	if id := e.attrs["ri:account-id"]; e.name == "ri:user" && id != "" {
		return []string{id}
	}
	for _, c := range e.children {
		out = append(out, without(c.mentions(), out)...)
	}
	return out
}

// pageEvent looks up the words of a page, a blog post or a comment, and whom they name.
//
// WHOM THE VERSION BEFORE NAMED IS LEFT OUT, and so is what a page said then already: each
// save would wake them once more.
func pageEvent(ctx context.Context, run *module.Run, q module.FetchQuestion) (module.FetchAnswer, error) {
	type thing struct {
		ID      json.Number `json:"id"`
		Version int         `json:"version"`
	}
	var d struct{ Page, Blog, Comment thing }
	if err := json.Unmarshal(q.Delivery.Body, &d); err != nil {
		return module.FetchAnswer{}, err
	}
	a, event := atSite(run, q), q.Delivery.Query["event"]
	changed := strings.HasSuffix(event, "_updated")
	of, kinds := cmp.Or(d.Blog, d.Page), []string{"pages"}
	switch {
	case strings.HasPrefix(event, "comment_"):
		of, kinds = d.Comment, commentKinds
	case strings.HasPrefix(event, "blog_"):
		kinds = []string{"blogposts"}
	}
	var w wording
	err := error(&module.Refused{Said: "Confluence's delivery names nothing to look up."})
	for i, kind := range kinds {
		if of.ID == "" {
			break
		}
		w, err = wordingOf(ctx, a, "/"+kind+"/"+url.PathEscape(of.ID.String()), of.Version)
		if i == len(kinds)-1 || !gone(err) {
			break
		}
	}
	if no := denied(err); no != nil {
		return module.FetchAnswer{}, &module.Refused{Said: "Confluence does not show it" + no.reason()}
	}
	if err != nil {
		return module.FetchAnswer{}, err
	}
	out := pageLooked{Page: cmp.Or(w.Page, w.Post), On: shortened(w.About.On, 200)}
	if changed {
		was, err := w.before(ctx, a)
		if err != nil {
			return module.FetchAnswer{}, err
		}
		w.mentions = without(w.mentions, was.mentions)
		if out.Page == "" { // a comment is short, and is told whole
			w.blocks = without(w.blocks, was.blocks)
		}
	}
	out.Text, out.Mentions = shortened(strings.Join(w.blocks, "\n\n"), mostTold), w.mentions
	return module.FetchAnswer{Fetched: out}, nil
}
