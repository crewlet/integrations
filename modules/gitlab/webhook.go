package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// hookName is what a webhook of ours is called at GitLab.
const hookName = "Crewlet"

// events are all that GitLab's webhooks can bring, and whether ours do. EACH IS SAID: one
// left out has GitLab's own default, which for a push is on.
var events = map[string]bool{
	"issues_events": true, "merge_requests_events": true, "note_events": true, "pipeline_events": true,

	"push_events": false, "tag_push_events": false, "confidential_issues_events": false,
	"confidential_note_events": false, "job_events": false, "wiki_page_events": false,
	"deployment_events": false, "feature_flag_events": false, "releases_events": false,
	"emoji_events": false, "milestone_events": false, "repository_update_events": false,
	"resource_access_token_events": false, "resource_deploy_token_events": false, "vulnerability_events": false,
}

// hook is a webhook as GitLab shows it.
type hook struct {
	ID          int64  `json:"id"`
	URL         string `json:"url"`
	Name        string `json:"name"`
	Description string `json:"description"`

	// Project is the number of the project it is on, and 0 for the group's.
	Project int64 `json:"project_id"`

	// Signs is whether GitLab has a key to sign with. It never says which.
	Signs bool `json:"signing_token_present"`

	// Checks is whether GitLab looks at the certificate of the address.
	Checks bool `json:"enable_ssl_verification"`

	// Alert is `executable` while GitLab sends to it. After failures GitLab stops, until
	// Until or for good.
	Alert string    `json:"alert_status"`
	Until time.Time `json:"disabled_until"`

	on map[string]bool
}

func (h *hook) UnmarshalJSON(raw []byte) error {
	type plain hook
	if err := json.Unmarshal(raw, (*plain)(h)); err != nil {
		return err
	}
	all := map[string]any{}
	if err := json.Unmarshal(raw, &all); err != nil {
		return err
	}
	h.on = map[string]bool{}
	for name := range events {
		h.on[name], _ = all[name].(bool)
	}
	return nil
}

func (h hook) stopped() bool { return h.Alert != "" && h.Alert != "executable" }

// markOf is how a webhook of this connection is known for good: a word of its own in the
// description, which stays when the engine's address changes, and which no other
// deployment's webhook has.
func markOf(mark string) string { return "Kept by Crewlet. An edit is undone. Mark: " + mark }

// keyed is what stands behind the mark, before the fingerprint of the key.
const keyed = ", key: "

// hooking is the webhook of one connection on its way to what it has to be.
type hooking struct {
	*owner
	q    module.WebhookQuestion
	mark string

	found []module.Found
}

// ours is whether the webhook is this connection's, whichever key it was made with.
func (w *hooking) ours(h hook) bool {
	marked, _, _ := strings.Cut(h.Description, keyed)
	return w.q.Address != "" && h.URL == w.q.Address || w.mark != "" && marked == markOf(w.mark)
}

// described is the webhook's description: the mark, and which key GitLab was given with
// it. GitLab shows that it has a key and never which, so this is how an older one is seen.
func (w *hooking) described() string {
	if w.q.Fingerprint == "" { // an engine that is older than fingerprints
		return markOf(w.mark)
	}
	return markOf(w.mark) + keyed + w.q.Fingerprint
}

// right is whether the webhook is what [hooking.body] makes one.
func (w *hooking) right(h hook) bool {
	description, _ := h.note()
	if h.URL != w.q.Address || h.Name != hookName || description != w.described() || !h.Signs || !h.Checks {
		return false
	}
	for name, on := range events {
		if h.on[name] != on {
			return false
		}
	}
	return true
}

// body is all of a webhook, with the note that it has.
//
// THE KEY IS THE signing_token, WITH WHICH GITLAB SIGNS. What it calls `token` it sends
// along with each delivery as it is.
func (w *hooking) body(stopped time.Time) map[string]any {
	body := map[string]any{
		"url": w.q.Address, "name": hookName, "description": withNote(w.described(), stopped),
		"signing_token": module.Secret("company.signing_key"), "enable_ssl_verification": true,
	}
	for name, on := range events {
		body[name] = on
	}
	return body
}

func (w *hooking) hooksPath(place string) string { return w.place(place) + "/hooks" }

func (w *hooking) hooks(ctx context.Context, place string) ([]hook, error) {
	all, err := list[hook](ctx, w.api, w.hooksPath(place))
	return slices.DeleteFunc(all, func(h hook) bool { return !w.ours(h) }), err
}

// notServed is whether GitLab has no webhooks of groups to offer: it says so of a plan
// without them as of a page that is not there.
func notServed(err error) bool {
	return faultOf(err, module.OutcomeGone, module.OutcomeForbidden) != nil
}

// webhook sees to it that GitLab sends its events to the engine's address: from the group
// where its plan has that, and else from each project.
//
// NEVER FROM BOTH, since each event would come twice. So the place that is not used is
// looked at as well, and ours is taken away there.
func webhook(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.WebhookAnswer{}, err
	}
	w := &hooking{owner: o, q: q, mark: q.Company.Text("mark")}
	if q.Want == module.WantGone {
		return module.WebhookAnswer{}, w.withdraw(ctx)
	}
	if w.mark == "" {
		w.mark = strings.ToLower(rand.Text()[:12])
	}
	whole, err := w.onGroup(ctx)
	if err != nil {
		return module.WebhookAnswer{}, err
	}
	if err := w.keep(ctx, whole); err != nil {
		return module.WebhookAnswer{}, err
	}
	answer := module.WebhookAnswer{Found: w.found}
	if !q.Test {
		answer.Keep = map[string]string{"mark": w.mark}
	}
	return answer, nil
}

// onGroup is whether the webhook goes on the group.
//
// THE PLAN IS ASKED FOR, AND NEVER CONCLUDED FROM A REFUSAL: a group on GitLab.com's free
// plan takes a webhook, and never sends to it. The group itself doesn't say that it is
// free, and its namespace does. One's own GitLab says nothing at either.
func (w *hooking) onGroup(ctx context.Context) (bool, error) {
	choice := w.q.Company.Text("webhook_on")
	if choice == "projects" {
		return false, nil
	}
	plan := w.group.Plan
	if plan == "" {
		var space struct {
			Plan string `json:"plan"`
		}
		if err := w.get(ctx, "/namespaces/"+number(w.group.ID), &space); err != nil && !notServed(err) {
			return false, err
		}
		plan = space.Plan
	}
	served := plan != "free" && plan != "default"
	if served {
		_, err := w.hooks(ctx, "")
		if err != nil && !notServed(err) {
			return false, w.refusedHook("", err)
		}
		served = err == nil
	}
	if !served && choice == "group" {
		return false, &module.Refused{
			Said:   "The plan of " + w.group.Path + " has no webhooks of a group, which begin with GitLab Premium.",
			Remedy: "Choose the group, or each project, as the place of the webhook", URL: w.members(),
		}
	}
	return served, nil
}

// mostHooked is how many projects get a webhook of their own where the company names
// none: each of them is looked at on every sync.
const mostHooked = 100

// hooked are the projects that get a webhook each: those the company names, or all of the
// group's.
func (w *hooking) hooked(ctx context.Context) ([]string, error) {
	if named := listed(w.q.Question); len(named) > 0 {
		missing, err := w.missing(ctx, named) // the company's own check tells of these
		return slices.DeleteFunc(named, func(p string) bool { return slices.Contains(missing, p) }), err
	}
	all, err := w.projects(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range all {
		if !p.Archived {
			out = append(out, p.Path)
		}
	}
	if len(out) > mostHooked {
		return nil, &module.Refused{
			Said:   "The plan of " + w.group.Path + " has no webhooks of a group, and with " + number(int64(len(out))) + " projects it has too many to keep one on each.",
			Remedy: "Name the projects the agents work on in the settings, " + number(mostHooked) + " at the most, or take a plan with webhooks of a group",
		}
	}
	return out, nil
}

// keep has one webhook of ours in each place where there is to be one, and none in the
// others.
func (w *hooking) keep(ctx context.Context, whole bool) error {
	if whole {
		if err := w.one(ctx, ""); err != nil {
			return err
		}
		if w.q.Test {
			return nil
		}
		return each(listed(w.q.Question), func(_ int, project string) error { return w.none(ctx, project) })
	}
	projects, err := w.hooked(ctx)
	if err != nil {
		return err
	}
	if len(projects) == 0 {
		w.found = append(w.found, module.Found{
			Kind: module.IngressPending, Title: "No project to listen to", About: "projects",
			Said: "The group has no project yet, so there is nothing to put the webhook on. Crewlet adds it once there is one.",
		})
	}
	// ONE AFTER THE OTHER WHERE IT MAY WRITE, so that a refusal stops at the first.
	for _, project := range projects {
		if err := w.one(ctx, project); err != nil {
			return err
		}
	}
	if w.q.Test {
		return nil
	}
	return w.none(ctx, "")
}

// one leaves exactly one webhook of ours there, as it has to be, and for a look says what
// is not so. It writes nothing where nothing differs.
func (w *hooking) one(ctx context.Context, place string) error {
	held, err := w.hooks(ctx, place)
	if err != nil {
		return w.refusedHook(place, err)
	}
	if w.q.Test {
		w.look(place, held)
		return nil
	}
	for i, h := range held {
		if i > 0 {
			if err := w.remove(ctx, place, h.ID); err != nil {
				return err
			}
		}
	}
	if len(held) == 0 {
		var made hook
		if err := w.call(ctx, http.MethodPost, w.hooksPath(place), w.body(time.Time{}), &made); err != nil {
			return w.refusedHook(place, err)
		}
		if err := w.confirm(ctx, place, made.ID); err != nil {
			// One that GitLab can't sign for brings events that nobody takes. DETACHED, or a
			// run that is over leaves it.
			return errors.Join(err, w.remove(context.WithoutCancel(ctx), place, made.ID))
		}
		return nil
	}
	h := held[0]
	description, stopped := h.note()
	if !w.right(h) || h.Description != withNote(description, stopped) { // a note that is over goes
		if err := w.call(ctx, http.MethodPut, w.hooksPath(place)+"/"+number(h.ID), w.body(stopped), nil); err != nil {
			return w.refusedHook(place, err)
		}
		if err := w.confirm(ctx, place, h.ID); err != nil {
			return err
		}
	}
	switch {
	case h.stopped():
		w.wakes(ctx, place, h)
	case !stopped.IsZero():
		w.tellsMissed(place, stopped)
	}
	return nil
}

// confirm reads a webhook back after it was written. THE ANSWER TO A WRITE PROVES
// NOTHING: a GitLab before 19.1 takes the key, says yes, and signs nothing.
func (w *hooking) confirm(ctx context.Context, place string, id int64) error {
	var h hook
	if err := w.get(ctx, w.hooksPath(place)+"/"+number(id), &h); err != nil {
		return w.refusedHook(place, err)
	}
	if description, _ := h.note(); h.Signs && description == w.described() {
		return nil
	}
	return &module.Refused{
		Said:   "This GitLab can't sign what its webhooks send, so nobody could tell its events from somebody else's.",
		Remedy: "Update GitLab to 19.1 or newer",
	}
}

// look says what is not as it has to be.
func (w *hooking) look(place string, held []hook) {
	f := module.Found{URL: w.link(w.settingsOf(place))}
	switch {
	case len(held) == 0:
		f.Kind, f.Title, f.Said = module.IngressPending, "Webhook not registered yet", "There is no webhook on "+w.at(place)+". Crewlet registers it at the next sync."
	case len(held) > 1 || w.mark != "" && !w.right(held[0]):
		f.Kind, f.Title, f.Said = module.IngressBlocked, "Webhook changed at GitLab", "The webhook on "+w.at(place)+" is not as Crewlet made it. Crewlet corrects it at the next sync."
	case held[0].stopped():
		f.Kind, f.Title, f.Said = module.IngressBlocked, "GitLab stopped its webhook", "After failures GitLab sends no more to the webhook on "+w.at(place)+". Crewlet wakes it at the next sync."
	default:
		if _, stopped := held[0].note(); !stopped.IsZero() {
			w.tellsMissed(place, stopped)
		}
		return
	}
	w.finds(f)
}

// mostFound is how much the engine takes of what is found.
const mostFound = 20

func (w *hooking) finds(f module.Found) {
	if len(w.found) < mostFound {
		w.found = append(w.found, f)
	}
}

func (w *hooking) at(place string) string {
	if place == "" {
		return "the group " + w.group.Path
	}
	return place
}

func (w *hooking) settingsOf(place string) string {
	if place == "" {
		return "/groups/" + w.group.Path + "/-/hooks"
	}
	return "/" + place + "/-/hooks"
}

// wakes has GitLab send to the webhook again, and says what is lost, or that it stays
// stopped.
func (w *hooking) wakes(ctx context.Context, place string, h hook) {
	// The address and the description are by now what they have to be, and no more what h has.
	err := w.wake(ctx, w.hooksPath(place)+"/"+number(h.ID), hook{URL: w.q.Address, Description: w.described()})
	if err == nil {
		w.tellsMissed(place, time.Now())
		return
	}
	span := "for good"
	if !h.Until.IsZero() {
		span = "until " + until(h.Until)
	}
	w.finds(module.Found{
		Kind: module.IngressBlocked, Title: "GitLab stopped its webhook",
		Said:   "After failures GitLab sends no more to the webhook on " + w.at(place) + " " + span + ", and could not be woken: " + err.Error(),
		Remedy: "Once this deployment can be reached, open the webhook at GitLab and send it a test",
		URL:    w.link(w.settingsOf(place)),
	})
}

// none takes away what is ours there. A project that is gone, and a group whose plan has
// no webhooks, have none.
func (w *hooking) none(ctx context.Context, place string) error {
	held, err := w.hooks(ctx, place)
	if notServed(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, h := range held {
		if err := w.remove(ctx, place, h.ID); err != nil {
			return err
		}
	}
	return nil
}

func (w *hooking) remove(ctx context.Context, place string, id int64) error {
	err := w.call(ctx, http.MethodDelete, w.hooksPath(place)+"/"+number(id), nil, nil)
	if err == nil || gone(err) {
		return nil
	}
	return w.refusedHook(place, err)
}

// withdraw takes away every webhook of ours, IN ALL OF THE GROUP'S PROJECTS: nobody
// remembers which of them the company once named.
func (w *hooking) withdraw(ctx context.Context) error {
	if err := w.none(ctx, ""); err != nil {
		return err
	}
	all, err := w.projects(ctx)
	if err != nil {
		return err
	}
	projects := listed(w.q.Question)
	for _, p := range all {
		projects = append(projects, p.Path)
	}
	return each(paths(projects), func(_ int, project string) error { return w.none(ctx, project) })
}

func (w *hooking) refusedHook(place string, err error) error {
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone, module.OutcomeWrong)
	if no == nil {
		return err
	}
	return &module.Refused{
		Said:   "GitLab did not let Crewlet keep its webhook on " + w.at(place) + no.reason(),
		Remedy: "Make @" + w.me.Username + " an owner of the group, or see to what GitLab names",
		URL:    w.link(w.settingsOf(place)),
	}
}
