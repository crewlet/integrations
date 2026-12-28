package play

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const mostNotes = 500 // characters of a release's notes in one language

// ofTrack is the call that changes a track's releases.
func (p planner) ofTrack(app, track string) (*growth.Call, error) {
	call, err := catalog.New(inPublisher+"edits.tracks.patch", map[string]string{"packageName": app, "track": track, "editId": noEdit}, nil, map[string]any{})
	call, _, err = p.h.made(call, err)
	return call, err
}

// putting is the step that puts releases on a track, as that is in this edit, which does says.
func (p planner) putting(ctx context.Context, call *growth.Call, edit string, does func([]map[string]any) (string, []map[string]any, []module.PlanField, error)) ([]step, error) {
	was, _, err := before(ctx, p.play, call, edit)
	if err != nil {
		return nil, err
	}
	track := call.Path["track"]
	if was == nil {
		return nil, growth.Refuse("There is no track %s. The tool tracks lists them.", track)
	}
	now := releasesOf(was)
	var there []string
	for _, one := range now {
		there = append(there, inWords(one))
	}
	to, next, fields, err := does(now)
	if err != nil {
		return nil, err
	}
	list := []any{}
	for _, one := range next {
		list = append(list, one)
	}
	call.Body = map[string]any{"track": track, "releases": list}
	s := step{call: call, class: classOf(call, was), does: asked(to), change: module.PlanChange{About: "The track " + track, To: asked(to), Fields: fields}, judged: was}
	if len(there) > 0 {
		s.notes = []string{"On " + track + " now: " + strings.Join(there, "; ")}
	}
	return []step{s}, nil
}

// inWords is a release in one line.
func inWords(one map[string]any) string {
	out := codesOf(one["versionCodes"])
	if out == "" {
		out = "no version"
	}
	out += " " + fmt.Sprint(one["status"])
	if f := one["userFraction"]; f != nil {
		out += " for " + share(f)
	}
	return growth.Line(out, 300)
}

// share is a part of an app's users, as people write one.
func share(v any) string {
	f, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil {
		return ""
	}
	return strconv.FormatFloat(math.Round(f*1e6)/1e4, 'f', -1, 64) + "% of users"
}

// haltRelease stops a rollout, and leaves every other release of the track as it is.
func haltRelease(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		App   string   `json:"app"`
		Track string   `json:"track"`
		Codes []string `json:"version_codes"`
		commits
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	p := planning(run, q)
	call, err := p.ofTrack(a.App, a.Track)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	return p.commit(ctx, a.App, a.commits, "", func(edit string) ([]step, error) {
		return p.putting(ctx, call, edit, func(now []map[string]any) (string, []map[string]any, []module.PlanField, error) {
			var rolling []int
			for i, one := range now {
				if one["status"] == "inProgress" && (len(a.Codes) == 0 || codesOf(texts(a.Codes)) == codesOf(one["versionCodes"])) {
					rolling = append(rolling, i)
				}
			}
			switch {
			case len(rolling) == 0:
				return "", nil, nil, growth.Refuse("No such release is rolling out on %s. The tool tracks says what is there.", a.Track)
			case len(rolling) > 1:
				return "", nil, nil, growth.Refuse("%d releases are rolling out on %s. Say which one in version_codes.", len(rolling), a.Track)
			}
			one := now[rolling[0]]
			fields := []module.PlanField{{Name: "status", Before: "inProgress", After: "halted"}}
			if f := one["userFraction"]; f != nil {
				fields = append(fields, module.PlanField{Name: "user_fraction", Label: "Rolled out to", Before: share(f), After: share(f)})
			}
			one["status"] = "halted"
			return "halt " + codesOf(one["versionCodes"]) + " on " + a.Track, now, fields, nil
		})
	})
}

func texts(all []string) []any {
	var out []any
	for _, one := range all {
		out = append(out, strings.TrimSpace(one))
	}
	return out
}

// rollout is a release as an agent asks for it. What it leaves out stays as the release has it.
type rollout struct {
	App       string   `json:"app"`
	Track     string   `json:"track"`
	Codes     []string `json:"version_codes"`
	Status    string   `json:"status"`
	Fraction  *float64 `json:"user_fraction"`
	Name      string   `json:"name"`
	Notes     []string `json:"release_notes"`
	Countries []string `json:"countries"`
	Priority  *float64 `json:"in_app_update_priority"`
	commits
}

// release rolls versions out on a track, or changes a release that is there.
func release(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a rollout
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	notes, err := a.checked()
	if err != nil {
		return none, err
	}
	p := planning(run, q)
	call, err := p.ofTrack(a.App, a.Track)
	if err != nil {
		return none, err
	}
	return p.commit(ctx, a.App, a.commits, "", func(edit string) ([]step, error) {
		var rest []string
		steps, err := p.putting(ctx, call, edit, func(now []map[string]any) (string, []map[string]any, []module.PlanField, error) {
			was := releaseWith(now, texts(a.Codes))
			rest = beside(now, texts(a.Codes))
			next, err := a.over(was, notes)
			if err != nil {
				return "", nil, nil, err
			}
			fields := differs(was, next)
			if len(fields) == 0 {
				return "", nil, nil, growth.Refuse("It is so already, and there is nothing to change.")
			}
			to := "release " + codesOf(next["versionCodes"]) + " on " + a.Track + " to "
			if f := next["userFraction"]; f != nil {
				to += share(f)
			} else {
				to += "everyone"
			}
			return to, []map[string]any{next}, fields, nil
		})
		if err == nil && len(rest) > 0 {
			steps[0].notes = append(steps[0].notes, "This leaves out "+strings.Join(rest, "; ")+". Google does not say whether that stays on the track, so allow this only if it may go.")
		}
		return steps, err
	})
}

// beside are the releases of a track that go unsaid where the one with these version codes is sent
// alone, in words.
//
// GOOGLE'S EXAMPLES SEND A RELEASE ALONE, and everyone keeps the completed one before it. They do not
// say what becomes of a draft, of a halted release or of another that is rolling out.
func beside(now []map[string]any, codes any) []string {
	var out []string
	for _, one := range now {
		if one["status"] != "completed" && codesOf(one["versionCodes"]) != codesOf(codes) {
			out = append(out, inWords(one))
		}
	}
	return out
}

const digits = "0123456789"

// checked refuses what Google would, before anything is read, and is the notes by their language.
func (a rollout) checked() ([]any, error) {
	if len(a.Codes) == 0 || slices.ContainsFunc(a.Codes, func(code string) bool {
		code = strings.TrimSpace(code)
		return code == "" || strings.Trim(code, digits) != ""
	}) {
		return nil, growth.Refuse("version_codes are the numbers of the builds, such as 42. The tool tracks and edits.bundles.list say which there are.")
	}
	rolls := a.Status == "inProgress"
	switch f := a.Fraction; {
	case !rolls && a.Status != "completed":
		return nil, growth.Refuse("status is inProgress for a part of the users, or completed for all of them. A draft is made with change and edits.tracks.patch.")
	case f != nil && (!rolls || *f <= 0 || *f >= 1):
		return nil, growth.Refuse("user_fraction goes with inProgress, and is above 0 and below 1.")
	case len(a.Countries) > 0 && !rolls:
		return nil, growth.Refuse("Google takes countries for a release that is inProgress alone.")
	case a.Priority != nil && (*a.Priority < 0 || *a.Priority > 5 || *a.Priority != math.Trunc(*a.Priority)):
		return nil, growth.Refuse("in_app_update_priority is 0 to 5.")
	}
	var notes []any
	taken := map[string]bool{}
	for _, one := range a.Notes {
		language, text, is := strings.Cut(one, "=")
		language, text = strings.TrimSpace(language), strings.TrimSpace(text)
		switch n := utf8.RuneCountInString(text); {
		case !is || !growth.IsID(language) || n == 0 || taken[language]:
			return nil, growth.Refuse("In release_notes stands each language once, as en-US=What is new.")
		case n > mostNotes:
			return nil, growth.Refuse("The notes in %s have %d characters, and Google takes %d.", language, n, mostNotes)
		}
		taken[language] = true
		notes = append(notes, map[string]any{"language": language, "text": text})
	}
	return notes, nil
}

// over is the release that the agent asks for, on top of what the track has of it already.
func (a rollout) over(was map[string]any, notes []any) (map[string]any, error) {
	next := map[string]any{}
	for name, v := range was {
		next[name] = v
	}
	next["versionCodes"], next["status"] = texts(a.Codes), a.Status
	switch {
	case a.Status == "completed":
		// Google has neither for a release that everyone gets.
		delete(next, "userFraction")
		delete(next, "countryTargeting")
	case a.Fraction != nil:
		next["userFraction"] = *a.Fraction
	case next["userFraction"] == nil:
		return nil, growth.Refuse("Say in user_fraction which part of the users gets it, such as 0.1.")
	}
	if a.Name != "" {
		next["name"] = a.Name
	}
	if len(notes) > 0 {
		next["releaseNotes"] = notes
	}
	if len(a.Countries) > 0 {
		next["countryTargeting"] = map[string]any{"countries": texts(a.Countries)}
	}
	if a.Priority != nil {
		next["inAppUpdatePriority"] = int(*a.Priority)
	}
	return next, nil
}

// differs is what a release changes, field by field, with its notes by their language.
func differs(was, next map[string]any) []module.PlanField {
	var out []module.PlanField
	add := func(name, label, before, after string) {
		if before != after {
			out = append(out, module.PlanField{Name: name, Label: label, Before: before, After: after})
		}
	}
	text := func(v any) string {
		if v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
	part := func(of map[string]any) string {
		if of["userFraction"] == nil {
			return ""
		}
		return share(of["userFraction"])
	}
	add("version_codes", "", codesOf(was["versionCodes"]), codesOf(next["versionCodes"]))
	add("status", "", text(was["status"]), text(next["status"]))
	add("user_fraction", "Rolled out to", part(was), part(next))
	add("name", "", text(was["name"]), text(next["name"]))
	add("countries", "", countriesOf(was), countriesOf(next))
	add("in_app_update_priority", "", text(was["inAppUpdatePriority"]), text(next["inAppUpdatePriority"]))
	before, after := notesOf(was), notesOf(next)
	for _, language := range languages(before, after) {
		if before[language] == after[language] {
			continue
		}
		if len(out) == 39 {
			// The engine takes 40 fields of one change, and the request has all of them.
			return append(out, module.PlanField{Name: "more", Label: "More languages", After: "they stand in the request alone"})
		}
		out = append(out, module.PlanField{Name: fmt.Sprintf("notes_%d", len(out)), Label: "Notes in " + language, Before: before[language], After: after[language]})
	}
	return out
}

func countriesOf(release map[string]any) string {
	list, _ := growth.Lookup(release, "countryTargeting.countries").([]any)
	var out []string
	for _, one := range list {
		out = append(out, fmt.Sprint(one))
	}
	if growth.Lookup(release, "countryTargeting.includeRestOfWorld") == true {
		out = append(out, "the rest of the world")
	}
	return strings.Join(out, ", ")
}

func notesOf(release map[string]any) map[string]string {
	list, _ := release["releaseNotes"].([]any)
	out := map[string]string{}
	for _, v := range list {
		one, _ := v.(map[string]any)
		language, _ := one["language"].(string)
		out[language], _ = one["text"].(string)
	}
	return out
}

func languages(all ...map[string]string) []string {
	var out []string
	for _, notes := range all {
		for language := range notes {
			out = append(out, language)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
