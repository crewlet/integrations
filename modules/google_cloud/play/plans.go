package play

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	mostSteps = 10 // an administrator reads 10 changes at the most

	// brought is the edit that a plan opens, in the writes after that.
	brought = "edit.id"
)

// commits is how the edit of a call is committed, which every tool that makes one takes.
type commits struct {
	Cancel bool `json:"cancel_review"`
	Unsent bool `json:"not_sent_for_review"`
}

// planner plans one call of an agent's.
type planner struct {
	q    module.PlanQuestion
	h    holder
	play *http.Client // signs as the agent
}

func planning(run *module.Run, q module.PlanQuestion) planner {
	return planner{q: q, h: held(q.Question, q.Agent), play: run.HTTP(asAgent)}
}

// step is one change of a plan.
type step struct {
	call   *growth.Call
	class  growth.Class
	does   string            // as in [module.PlanWrite.To]
	change module.PlanChange // without About where another step's says it
	notes  []string

	judged any  // what it changes, as that is now
	fresh  bool // there is no such thing yet
	idle   bool // that is so already
}

// step looks at what a call changes, in this edit where it is made in one.
func (p planner) step(ctx context.Context, call *growth.Call, edit string) (step, error) {
	was, seen, err := before(ctx, p.play, call, edit)
	if err != nil {
		return step{}, err
	}
	does := doing(call)
	s := step{call: call, class: classOf(call, was), does: does, change: module.PlanChange{About: about(call), To: does}, judged: judged(call, was), fresh: seen && was == nil}
	if call.Op.Why != "" {
		s.notes = append(s.notes, call.Op.Why)
	}
	switch method := call.Op.Method; {
	case call.File != nil:
		s.change.Fields = []module.PlanField{{Name: "file", After: fileOf(*call.File)}}
		return s, nil
	case strings.HasPrefix(call.Op.ID, inPublisher+"orders."):
		s.change.Fields = paid(was)
	case !seen && call.Op.Method != http.MethodDelete && (method != http.MethodPost || strings.Contains(strings.ToLower(call.Op.URL), ":batchupdate")):
		s.notes = append(s.notes, "Crewlet has not read what is there now, so only the new values stand here.")
	}
	changes := changesOf(call, was)
	s.idle = was != nil && len(changes) == 0 && (call.Op.Method == http.MethodPatch || call.Op.Method == http.MethodPut)
	fields, more := growth.Fields(changes)
	if s.change.Fields = append(s.change.Fields, fields...); more > 0 {
		s.notes = append(s.notes, fmt.Sprintf("%d more fields stand in the request alone.", more))
	}
	return s, nil
}

// changesOf are the fields that a call changes. A PUT puts its body in the place of all there was,
// so what it leaves out is taken away, but for what names the thing itself.
func changesOf(call *growth.Call, was map[string]any) []growth.Change {
	c := *call
	if call.Op.Method == http.MethodPatch || call.Op.Method == http.MethodPut {
		c.Was = was
	}
	changes := c.Changes()
	if call.Op.Method == http.MethodPut {
		for _, name := range slices.Sorted(maps.Keys(was)) {
			value, _ := was[name].(string)
			if growth.Lookup(call.Body, name) == nil && !slices.Contains(slices.Collect(maps.Values(call.Path)), value) {
				changes = append(changes, growth.Change{Path: name, Was: was[name]})
			}
		}
	}
	return slices.DeleteFunc(changes, func(one growth.Change) bool { return same(one.Was, one.Now) })
}

// judged is what a plan rests on of what is there now. Google's address for a picture is another
// one each time, so pictures are known by what is in them.
func judged(call *growth.Call, was map[string]any) any {
	if strings.HasPrefix(call.Op.ID, inPublisher+"edits.images.") {
		var out []string
		for _, one := range imagesOf(was) {
			out = append(out, one.SHA256)
		}
		return out
	}
	return was
}

// fileOf is a file as an administrator reads it.
func fileOf(f module.File) string {
	return fmt.Sprintf("%s, %s, SHA-256 %s", growth.Line(f.Name, 200), size(f.Size), f.SHA256)
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// paid is what the buyer paid for an order, which is what a refund gives back.
func paid(order map[string]any) []module.PlanField {
	var out []module.PlanField
	if total := money(growth.Lookup(order, "total")); total != "" {
		out = append(out, module.PlanField{Name: "total", Label: "What the buyer paid", Before: total})
	}
	if state, _ := growth.Lookup(order, "state").(string); state != "" {
		out = append(out, module.PlanField{Name: "state", Label: "State of the order", Before: state})
	}
	return out
}

// money is an amount of Google's: whole units as a text, and billionths beside them.
func money(v any) string {
	of, _ := v.(map[string]any)
	currency, _ := growth.Lookup(of, "currencyCode").(string)
	if currency == "" {
		return ""
	}
	units, nanos := "0", "0"
	if u := growth.Lookup(of, "units"); u != nil {
		units = fmt.Sprint(u)
	}
	if n := growth.Lookup(of, "nanos"); n != nil {
		nanos = fmt.Sprint(n)
	}
	nanos = strings.Repeat("0", max(0, 9-len(nanos))) + nanos
	return units + "." + nanos[:2] + strings.TrimRight(nanos[2:], "0") + " " + currency
}

var inAddress = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\{([A-Za-z]+)\}`) })

// doing is what a call does, as [module.PlanWrite.To] is written.
func doing(call *growth.Call) string {
	text := inAddress().ReplaceAllStringFunc(does()[call.Op.ID], func(m string) string { return call.Path[m[1:len(m)-1]] })
	if call.Op.ID == inPublisher+"orders.refund" && call.Query.Get("revoke") == "true" {
		text += " and take back what it bought"
	}
	return asked(text)
}

// asked is text as the middle of a question that an administrator reads.
func asked(text string) string { return strings.TrimRight(growth.Line(text, 160), ".? ") }

// about is what stands in a call's address besides the app and whatever names a buyer.
func about(call *growth.Call) string {
	var out []string
	for _, m := range inAddress().FindAllStringSubmatch(call.Op.URL, -1) {
		if name := m[1]; !slices.Contains([]string{"packageName", "editId", "token", "purchaseToken", "developersId", "appStorePackageName"}, name) {
			out = append(out, call.Path[name])
		}
	}
	return growth.Line(cmp.Or(strings.Join(out, ", "), call.Path["packageName"], call.Path["name"], call.Path["developersId"], call.Path["appStorePackageName"]), 200)
}

// where is what a call is made in, behind what it does.
func where(in string) string {
	if id, is := strings.CutPrefix(in, "developers/"); is {
		return " in the developer account " + id
	}
	return " for " + in
}

// brings is what an agent reads of the answer to a method, beside that it was done.
var brings = map[string]map[string]string{
	"applications.deviceTierConfigs.create":    {"device_tier_config_id": "deviceTierConfigId"},
	"apprecovery.create":                       {"app_recovery_id": "appRecoveryId"},
	"edits.apks.upload":                        {"version_code": "versionCode"},
	"edits.bundles.upload":                     {"version_code": "versionCode"},
	"internalappsharingartifacts.uploadapk":    {"download_url": "downloadUrl"},
	"internalappsharingartifacts.uploadbundle": {"download_url": "downloadUrl"},
	"systemapks.variants.create":               {"variant_id": "variantId"},
}

// alone is the plan of a call that is made in no edit.
func (p planner) alone(ctx context.Context, call *growth.Call, in string) (module.PlanAnswer, error) {
	s, err := p.step(ctx, call, "")
	switch {
	case err != nil:
		return module.PlanAnswer{}, growth.Told(err, catalog.At)
	case s.idle:
		return module.PlanAnswer{}, growth.Refuse("It is so already, and there is nothing to change.")
	}
	return catalog.Plan(ctx, p.q.Tool, growth.Act{
		Call: call, To: s.does + where(in), Account: module.PlanAccount{ID: in, Name: in}, Notes: s.notes, Class: s.class,
		Changes: []module.PlanChange{s.change}, Judged: s.judged, Answer: brings[strings.TrimPrefix(call.Op.ID, inPublisher)],
	})
}

// commit is the plan of changes in one edit of an app: it opens the edit, makes them and commits
// it. look makes them of what is there now, in an edit that is thrown away. to is what they do
// together, and empty for one alone.
func (p planner) commit(ctx context.Context, app string, as commits, to string, look func(edit string) ([]step, error)) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var steps []step
	err := inEdit(ctx, p.play, app, func(edit string) (err error) {
		steps, err = look(edit)
		return err
	})
	if err != nil {
		return none, growth.Told(err, catalog.At)
	}
	act := growth.Act{To: cmp.Or(to, steps[0].does) + where(app), Account: module.PlanAccount{ID: app, Name: app}, Class: growth.Operate}
	var all []any
	var writes []module.PlanWrite
	for _, s := range steps {
		all = append(all, s.judged)
		if s.idle {
			continue
		}
		act.Class = max(act.Class, s.class)
		if s.change.About != "" {
			act.Changes = append(act.Changes, s.change)
		}
		for _, note := range s.notes {
			if !slices.Contains(act.Notes, note) {
				act.Notes = append(act.Notes, note)
			}
		}
		s.call.Path["editId"] = module.Brought(brought)
		var req *http.Request
		if req, err = s.call.Request(ctx); err != nil {
			return none, err
		}
		writes = append(writes, module.PlanWrite{To: s.does, As: asAgent, Request: req, Answer: brings[strings.TrimPrefix(s.call.Op.ID, inPublisher)]})
	}
	if len(writes) == 0 {
		return none, growth.Refuse("It is so already, and there is nothing to change.")
	}
	act.Judged = all
	query := url.Values{"changesInReviewBehavior": {"ERROR_IF_IN_REVIEW"}}
	if as.Cancel {
		// Whoever sent those changes for review is not asked, so an administrator is.
		act.Class = max(act.Class, growth.Public)
		query.Set("changesInReviewBehavior", "CANCEL_IN_REVIEW_AND_SUBMIT")
		act.Notes = append(act.Notes, "Where Google is reviewing changes of this app, this takes them back and sends them for review again, together with this.")
	}
	if as.Unsent {
		query.Set("changesNotSentForReview", "true")
		act.Notes = append(act.Notes, "A person then has to send it for review in Play Console.")
	}
	// The engine writes the edit's ID into the address, so the call is made with what stands for it.
	path := map[string]string{"packageName": app, "editId": noEdit}
	if act.Call, err = catalog.New(inPublisher+"edits.commit", path, query, nil); err != nil {
		return none, err
	}
	act.Call.Path["editId"] = module.Brought(brought)
	plan, err := catalog.Plan(ctx, p.q.Tool, act)
	if err != nil {
		return none, err
	}
	open, err := edits(ctx, "edits.insert", app, map[string]any{})
	if err != nil {
		return none, err
	}
	drop, err := edits(ctx, "edits.delete", app, nil)
	if err != nil {
		return none, err
	}
	last := plan.Writes[0]
	last.To = "commit the edit, and send it for review where Google reviews it"
	first := module.PlanWrite{Name: "edit", To: asked("open an edit of " + app), As: asAgent, Request: open, Answer: map[string]string{"id": "id"}}
	plan.Writes = append(append([]module.PlanWrite{first}, writes...), last)
	plan.Staged = true
	plan.Undo = &module.PlanWrite{To: "throw the edit away", As: asAgent, Request: drop}
	return plan, nil
}

// edits is a request of an edit itself, which the engine sends.
func edits(ctx context.Context, id, app string, body map[string]any) (*http.Request, error) {
	path := map[string]string{"packageName": app}
	if body == nil {
		path["editId"] = noEdit
	}
	call, err := catalog.New(inPublisher+id, path, nil, body)
	if err != nil {
		return nil, err
	}
	if body == nil {
		call.Path["editId"] = module.Brought(brought)
	}
	return call.Request(ctx)
}

// asking is what an agent gives for any change: one method, or several in one edit.
type asking struct {
	growth.Asked
	Steps string        `json:"steps"`
	Files []module.File `json:"files"`
	commits
}

// calls are what an agent asks for, and what they are made in. Several are of one app, each in an
// edit.
func (h holder) calls(a asking, tool string) ([]*growth.Call, string, error) {
	each := []growth.Asked{a.Asked}
	if a.Steps != "" {
		if a.Operation != "" || len(a.Path)+len(a.Query) > 0 || a.Body != "" {
			return nil, "", growth.Refuse("Give one operation, or steps, and not both.")
		}
		var err error
		if each, err = stepsOf(a.Steps); err != nil {
			return nil, "", err
		}
	}
	var out []*growth.Call
	app, sent := "", 0
	for i, one := range each {
		call, in, err := h.asked(one, tool)
		switch {
		case err != nil && len(each) > 1:
			return nil, "", growth.Refuse("Step %d: %s", i+1, err)
		case err != nil:
			return nil, "", err
		case a.Steps != "" && !staged(call.Op):
			return nil, "", growth.Refuse("%s is not made in an edit. Call it alone.", call.Op.ID)
		case i > 0 && in != app:
			return nil, "", growth.Refuse("All steps are for one app, and these are for %s and %s.", app, in)
		}
		if call.Op.Upload {
			if sent < len(a.Files) {
				if err = sends(call, a.Files[sent], fmt.Sprintf("args.files[%d]", sent)); err != nil {
					return nil, "", err
				}
			}
			sent++
		}
		app, out = in, append(out, call)
	}
	if sent != len(a.Files) {
		return nil, "", growth.Refuse("This sends %d files, and you gave %d in files. Give one for each method that uploads, in their order.", sent, len(a.Files))
	}
	return out, app, nil
}

// stepsOf reads several changes of one edit, as an agent gives them.
func stepsOf(text string) ([]growth.Asked, error) {
	var each []struct {
		Operation string          `json:"operation"`
		Path      map[string]any  `json:"path"`
		Query     map[string]any  `json:"query"`
		Body      json.RawMessage `json:"body"`
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	d.UseNumber()
	if err := d.Decode(&each); err != nil || len(each) == 0 || len(each) > mostSteps {
		return nil, growth.Refuse(`steps is a JSON list of 1 to %d changes, each as {"operation": "…", "path": {"packageName": "…"}, "query": {}, "body": {}}.`, mostSteps)
	}
	pairs := func(from map[string]any) []string {
		var out []string
		for _, name := range slices.Sorted(maps.Keys(from)) {
			out = append(out, name+"="+fmt.Sprint(from[name]))
		}
		return out
	}
	var out []growth.Asked
	for _, one := range each {
		if bytes.Equal(one.Body, []byte("null")) {
			one.Body = nil
		}
		out = append(out, growth.Asked{Operation: one.Operation, Path: pairs(one.Path), Query: pairs(one.Query), Body: string(one.Body)})
	}
	return out, nil
}

// How large a file Google takes, where that is less than what the engine sends at once.
const (
	mostPicture = 15 << 20
	mostPolicy  = 10 << 20
	mostFile    = 64 << 20
)

// sends has a call upload a file, which the agent gave at place.
func sends(call *growth.Call, f module.File, place string) error {
	most := int64(mostFile)
	switch id := strings.TrimPrefix(call.Op.ID, inPublisher); id {
	case "edits.images.upload", "appstoreappsreview.uploadimage":
		if most = mostPicture; !strings.HasPrefix(f.Type, "image/") {
			return growth.Refuse("%s is no picture, and Google takes nothing else there.", growth.Line(f.Name, 120))
		}
	case "appstoreappsreview.uploadappstoreapppolicydeclarationfile":
		most = mostPolicy
	default:
		f.Type = "" // Google takes a build as bytes, and as no ZIP file, which it is too
	}
	if f.Size > most {
		return growth.Refuse("%s has %s, and %s are the most.", growth.Line(f.Name, 120), size(f.Size), size(most))
	}
	call.File, call.Place = &f, place
	return nil
}

// change makes any change of the tool's kind.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a asking
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	p := planning(run, q)
	calls, in, err := p.h.calls(a, q.Tool)
	if err != nil {
		return none, err
	}
	if !staged(calls[0].Op) {
		if a.Cancel || a.Unsent {
			return none, growth.Refuse("%s is not made in an edit, so there is no review to say something of.", calls[0].Op.ID)
		}
		return p.alone(ctx, calls[0], in)
	}
	to := ""
	if len(calls) > 1 {
		to = fmt.Sprintf("make %d changes in one edit", len(calls))
	}
	return p.commit(ctx, in, a.commits, to, func(edit string) ([]step, error) { return p.steps(ctx, calls, edit) })
}

func (p planner) steps(ctx context.Context, calls []*growth.Call, edit string) ([]step, error) {
	var out []step
	for _, call := range calls {
		s, err := p.step(ctx, call, edit)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}
