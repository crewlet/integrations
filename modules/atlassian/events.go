package main

import (
	"cmp"
	"context"
	"encoding/json"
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

	// Given is from whom the issue went to whom, and Also what else the same save changed.
	Given string `json:"given,omitempty"`
	Also  string `json:"also,omitempty"`

	// Writer is whose words a comment has, and nobody WHERE SOMEBODY ELSE CHANGED IT LAST: Jira
	// doesn't say which of them are whose.
	Writer string `json:"writer,omitempty"`

	// Text is what was written, and Mentions whom it names, WHERE JIRA SENT IT AS A TREE: the
	// engine reads a text from a delivery, and nothing of a tree.
	Text     string   `json:"text,omitempty"`
	Mentions []string `json:"mentions,omitempty"`
}

// node is a part of a text in Atlassian's own format, which holds others.
type node struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Attrs struct {
		ID        string `json:"id"`
		Text      string `json:"text"`
		ShortName string `json:"shortName"`
		URL       string `json:"url"`
	} `json:"attrs"`
	Content []node `json:"content"`
}

// treeIn is the tree of nodes that a text is, and false for one that is markup, or nothing.
func treeIn(text json.RawMessage) (root node, is bool) {
	return root, json.Unmarshal(text, &root) == nil && root.Type != ""
}

// inline are the nodes that stand within a line. Each other is one of its own.
var inline = []string{"text", "mention", "emoji", "hardBreak", "inlineCard", "status", "date"}

// words are what the node says, with whom it names as Jira's markup has them, and by name: the
// markup alone says who that is to Jira only.
func (n node) words() string {
	switch n.Type {
	case "text":
		return n.Text
	case "mention":
		who := mentionOpens + n.Attrs.ID + mentionCloses
		if name := strings.TrimPrefix(n.Attrs.Text, "@"); name != "" {
			who += " (" + name + ")"
		}
		return who
	case "hardBreak":
		return "\n"
	case "inlineCard", "blockCard", "embedCard":
		return n.Attrs.URL
	case "emoji", "status":
		return cmp.Or(n.Attrs.Text, n.Attrs.ShortName)
	}
	var out strings.Builder
	for _, c := range n.Content {
		said := c.words()
		if !slices.Contains(inline, c.Type) {
			said = strings.TrimRight(said, "\n") + "\n"
		}
		out.WriteString(said)
	}
	return out.String()
}

// mentions are the accounts that the node names, at any depth, each once.
func (n node) mentions() (out []string) {
	if n.Type == "mention" && n.Attrs.ID != "" {
		return []string{n.Attrs.ID}
	}
	for _, c := range n.Content {
		out = append(out, without(c.mentions(), out)...)
	}
	return out
}

type user struct {
	ID string `json:"accountId"`
}

// issueEvent looks up who watches the issue, and puts into words what was changed, and what was
// written where that is a tree. Nobody has a new issue yet, so nobody is looked up for it.
func issueEvent(ctx context.Context, run *module.Run, q module.FetchQuestion) (module.FetchAnswer, error) {
	var d struct {
		Event   string `json:"webhookEvent"`
		User    user   `json:"user"`
		Comment struct {
			Author user            `json:"author"`
			By     user            `json:"updateAuthor"`
			Body   json.RawMessage `json:"body"`
		} `json:"comment"`
		Issue struct {
			ID     json.Number `json:"id"`
			Fields struct {
				Assignee    user            `json:"assignee"`
				Description json.RawMessage `json:"description"`
				Project     struct {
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
	out := issueLooked{Project: d.Issue.Fields.Project.Key, Changed: strings.Join(changesIn(d.Log.Items), "\n")}
	if i := slices.IndexFunc(d.Log.Items, isHandover); i >= 0 {
		out.Given = d.Log.Items[i].fromTo()
		out.Also = shortened(strings.Join(changesIn(slices.Delete(slices.Clone(d.Log.Items), i, i+1)), "; "), 500)
	}
	if d.Comment.By == (user{}) || d.Comment.By == d.Comment.Author {
		out.Writer = d.Comment.Author.ID
	}
	actor := cmp.Or(d.User.ID, d.Comment.By.ID)
	if owner := d.Issue.Fields.Assignee.ID; owner != "" && owner == actor {
		out.Project = nobodysProject
	}
	text := d.Issue.Fields.Description
	if strings.HasPrefix(d.Event, "comment_") {
		text = d.Comment.Body
	}
	if root, is := treeIn(text); is {
		out.Text, out.Mentions = shortened(strings.TrimSpace(root.words()), mostTold), root.mentions()
	}
	if d.Issue.ID != "" && d.Event != "jira:issue_created" {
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

// isHandover is whether the change gave the issue to somebody, or took it from them.
func isHandover(c fieldChange) bool { return c.Field == "assignee" }

// fromTo is what the field had and has, and nothing where Jira says neither.
func (c fieldChange) fromTo() string {
	before, after := cmp.Or(c.Before, c.From), cmp.Or(c.After, c.To)
	if before == "" && after == "" {
		return ""
	}
	return shortened(cmp.Or(before, "none"), 200) + " → " + shortened(cmp.Or(after, "none"), 200)
}

// changesIn is a line for each, as many as an event has room for.
func changesIn(all []fieldChange) (lines []string) {
	left := mostTold
	for _, c := range all {
		line := c.Field + " was changed"
		if !slices.Contains(longFields, c.Field) {
			what := c.fromTo()
			if what == "" {
				continue
			}
			line = c.Field + ": " + what
		}
		if left -= len(line); left < 0 {
			return append(lines, "…")
		}
		lines = append(lines, line)
	}
	return lines
}

// mostTold is how many characters of a text an event has. The rest is there to be read.
const mostTold = 6000

// pageLooked is what Confluence's events leave out: its deliveries have no words.
type pageLooked struct {
	Text     string   `json:"text,omitempty"`
	Mentions []string `json:"mentions,omitempty"`
	Page     string   `json:"page,omitempty"` // that a comment is on: a reply doesn't always say
	On       string   `json:"on,omitempty"`   // the words of the page that a comment is about

	// Somewhere is whether a comment is about words of the page THAT CONFLUENCE DID NOT SAY.
	Somewhere bool `json:"somewhere,omitempty"`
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
	var inline bool
	err := error(&module.Refused{Said: "Confluence's delivery names nothing to look up."})
	for i, kind := range kinds {
		if of.ID == "" {
			break
		}
		inline = kind == commentKinds[1]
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
	out.Somewhere = inline && out.On == ""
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
