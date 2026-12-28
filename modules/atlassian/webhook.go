package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Both products keep webhooks for an administrator under the same path. JIRA'S IS PUBLISHED,
// and Confluence's is not: it answers and delivers all the same.
const hooksPath = "/rest/webhooks/1.0/webhook"

// hook is a webhook as both products have one.
type hook struct {
	Self    string   `json:"self,omitempty"`
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Events  []string `json:"events"`
	Enabled bool     `json:"enabled"`

	// Without is whether the deliveries have no body.
	Without bool `json:"excludeBody"`

	// Secret is what Jira signs with. It never says which it has. Confluence takes one, and
	// signs nothing.
	Secret string `json:"secret,omitempty"`

	// Filters are Jira's, by which one can leave events out.
	Filters map[string]string `json:"filters,omitempty"`
}

// id is the end of its own address: there is no field for it.
func (h hook) id() string { return h.Self[strings.LastIndex(h.Self, "/")+1:] }

// hooking is the webhooks of one connection on their way to what they have to be.
type hooking struct {
	*site
	path string
	test bool
}

func hooksOf(ctx context.Context, run *module.Run, q module.WebhookQuestion, under string) (*hooking, []hook, error) {
	s, _, err := opened(ctx, run, q.Question)
	if err != nil {
		return nil, nil, err
	}
	w := &hooking{site: s, path: under + hooksPath, test: q.Test}
	var all []hook
	return w, all, w.refused(w.get(ctx, w.path, &all))
}

func (w *hooking) write(ctx context.Context, h hook, id string) (hook, error) {
	method, path := http.MethodPost, w.path
	if id != "" {
		method, path = http.MethodPut, path+"/"+url.PathEscape(id)
	}
	var made hook
	return made, w.refused(w.call(ctx, method, path, h, &made))
}

func (w *hooking) remove(ctx context.Context, all []hook) error {
	for _, h := range all {
		if h.id() == "" {
			continue
		}
		if err := w.call(ctx, http.MethodDelete, w.path+"/"+url.PathEscape(h.id()), nil, nil); err != nil && !gone(err) {
			return w.refused(err)
		}
	}
	return nil
}

// notYet is what a look finds of a webhook that is not as it has to be.
func (w *hooking) notYet(said string) module.WebhookAnswer {
	return module.WebhookAnswer{Found: []module.Found{{
		Kind: module.IngressPending, Title: "Not every event arrives yet", Said: said + " Crewlet puts it right with the next sync.",
	}}}
}

// jiraEvents are all that the definition reads, and no other: each event that nobody reads
// costs a request.
var jiraEvents = []string{
	"jira:issue_created", "jira:issue_updated", "jira:issue_deleted", "comment_created", "comment_updated", "comment_deleted",
}

// jiraWebhook keeps one webhook for all events, which Jira signs.
//
// JIRA NEVER SHOWS THE SECRET THAT IT HAS, so the fingerprint of the one it was told is kept.
func jiraWebhook(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
	w, all, err := hooksOf(ctx, run, q, "")
	if err != nil {
		return module.WebhookAnswer{}, err
	}
	kept := q.Company.Text("hook")
	ours := slices.DeleteFunc(all, func(h hook) bool { return h.id() != kept && (q.Address == "" || h.URL != q.Address) })
	if q.Want == module.WantGone {
		return module.WebhookAnswer{}, w.remove(ctx, ours)
	}
	id := ""
	if len(ours) > 0 {
		h := ours[0]
		id = h.id()
		if h.URL == q.Address && h.Enabled && !h.Without && sameTexts(h.Events, jiraEvents) && !filtered(h) && q.Company.Text("hook_print") == q.Fingerprint && id == kept {
			if q.Test || len(ours) == 1 {
				return module.WebhookAnswer{}, nil
			}
			return module.WebhookAnswer{}, w.remove(ctx, ours[1:])
		}
	}
	if q.Test {
		if id == "" {
			return w.notYet("Jira has no webhook of this connection."), nil
		}
		return w.notYet("Jira's webhook of this connection is not as it has to be."), nil
	}
	made, err := w.write(ctx, hook{
		Name: "Crewlet", URL: q.Address, Events: jiraEvents, Enabled: true, Secret: module.Secret("company.hook_secret"),
		Filters: map[string]string{"issue-related-events-section": ""},
	}, id)
	if err != nil {
		return module.WebhookAnswer{}, err
	}
	if id == "" {
		id = made.id()
	}
	if len(ours) > 1 {
		if err := w.remove(ctx, ours[1:]); err != nil {
			return module.WebhookAnswer{}, err
		}
	}
	return module.WebhookAnswer{Keep: map[string]string{"hook": id, "hook_print": q.Fingerprint}}, nil
}

// filtered is whether somebody left events out with a search of issues.
func filtered(h hook) bool {
	for _, jql := range h.Filters {
		if strings.TrimSpace(jql) != "" {
			return true
		}
	}
	return false
}

func sameTexts(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// confluenceEvents are all that the definition reads.
var confluenceEvents = []string{
	"page_created", "page_updated", "page_trashed", "page_removed", "page_moved", "page_restored", "blog_created", "blog_updated", "comment_created", "comment_updated",
}

// confluenceWebhooks keeps a webhook for each event. CONFLUENCE'S DELIVERIES SAY NEITHER WHAT
// HAPPENED NOR WHO SENT THEM, so the address of each has the event and the secret in it.
func confluenceWebhooks(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
	w, all, err := hooksOf(ctx, run, q, "/wiki")
	if err != nil {
		return module.WebhookAnswer{}, err
	}
	// Ours are at this connection's address, or have an id that was kept: the engine may have
	// another address by now, or none.
	known := strings.Split(q.Company.Text("hooks"), ",")
	var kept, extra []hook
	missing := slices.Clone(confluenceEvents)
	for _, h := range all {
		event, _ := strings.CutPrefix(h.Name, eventHook)
		at, query, _ := strings.Cut(h.URL, "?")
		here := q.Address != "" && at == q.Address
		if !here && !slices.Contains(known, h.id()) {
			continue
		}
		i := slices.Index(missing, event)
		// TODAY'S SECRET READS AS WITHHELD, and any other as it is.
		if i < 0 || !here || !h.Enabled || !slices.Equal(h.Events, []string{event}) || query != "event="+event+"&token=[withheld]" {
			extra = append(extra, h)
			continue
		}
		kept, missing = append(kept, h), slices.Delete(missing, i, i+1)
	}
	switch {
	case q.Want == module.WantGone:
		return module.WebhookAnswer{}, w.remove(ctx, append(kept, extra...))
	case q.Test && len(missing) > 0:
		return w.notYet("Confluence has no webhook for " + few(missing) + "."), nil
	case q.Test:
		return module.WebhookAnswer{}, nil
	}
	// THE NEW ONES FIRST, so that nothing is missed. What comes twice has one id.
	for _, event := range missing {
		h := hook{Name: eventHook + event, URL: q.Address + "?event=" + event + "&token=" + module.Secret("company.hook_token"), Events: []string{event}, Enabled: true}
		made, err := w.write(ctx, h, "")
		if err != nil {
			return module.WebhookAnswer{}, err
		}
		kept = append(kept, made)
	}
	var ids []string
	for _, h := range kept {
		ids = append(ids, h.id())
	}
	slices.Sort(ids)
	return module.WebhookAnswer{Keep: map[string]string{"hooks": strings.Join(ids, ",")}}, w.remove(ctx, extra)
}

// eventHook begins the name of a webhook of ours at Confluence.
const eventHook = "Crewlet: "
