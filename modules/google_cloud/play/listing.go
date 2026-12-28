package play

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// pictures are the kinds of them that a listing has.
var pictures = []string{"icon", "featureGraphic", "phoneScreenshots", "sevenInchScreenshots", "tenInchScreenshots", "tvBanner", "tvScreenshots", "wearScreenshots"}

type image struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// imagesOf are the pictures that Google lists.
func imagesOf(list map[string]any) []image {
	all, _ := growth.Lookup(list, "images").([]any)
	var out []image
	for _, v := range all {
		one, _ := v.(map[string]any)
		var got image
		got.ID, _ = one["id"].(string)
		got.URL, _ = one["url"].(string)
		got.SHA256, _ = one["sha256"].(string)
		out = append(out, got)
	}
	return out
}

// shown is a listing in one language.
type shown struct {
	Language string `json:"language"`
	Title    string `json:"title"`
	Short    string `json:"shortDescription"`
	Full     string `json:"fullDescription"`
	Video    string `json:"video"`
}

// listing reads what the store says of an app.
func listing(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		App      string `json:"app"`
		Language string `json:"language"`
		Type     string `json:"image_type"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	switch {
	case a.Type != "" && a.Language == "":
		return nil, growth.Refuse("Say in language whose pictures you want, such as en-US.")
	case a.Type != "" && !slices.Contains(pictures, a.Type):
		return nil, growth.Refuse("image_type is one of %s.", strings.Join(pictures, ", "))
	case a.Language != "" && !growth.IsID(a.Language):
		return nil, growth.Refuse("language is one such as en-US.")
	}
	if err := held(q.Question, q.Agent).app(a.App); err != nil {
		return nil, err
	}
	c := run.HTTP(asAgent)
	var details struct {
		Email    string `json:"contactEmail"`
		Phone    string `json:"contactPhone"`
		Website  string `json:"contactWebsite"`
		Language string `json:"defaultLanguage"`
	}
	var all struct {
		Listings []shown `json:"listings"`
	}
	var images map[string]any
	in := -1 // the listing in that language
	err := inEdit(ctx, c, a.App, func(edit string) error {
		at := editsOf(a.App) + "/" + url.PathEscape(edit)
		err := growth.Do(ctx, c, http.MethodGet, at+"/details", nil, &details)
		if err == nil {
			err = growth.Do(ctx, c, http.MethodGet, at+"/listings", nil, &all)
		}
		in = slices.IndexFunc(all.Listings, func(one shown) bool { return strings.EqualFold(one.Language, a.Language) })
		if err == nil && a.Type != "" && in >= 0 {
			err = growth.Do(ctx, c, http.MethodGet, at+"/listings/"+url.PathEscape(all.Listings[in].Language)+"/"+a.Type, nil, &images)
		}
		return err
	})
	if err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Default language: %s. Contact: %s\n", growth.Line(details.Language, 40),
		growth.Line(strings.Join(slices.DeleteFunc([]string{details.Email, details.Phone, details.Website}, func(v string) bool { return v == "" }), ", "), 400))
	if a.Language == "" {
		for _, one := range all.Listings {
			fmt.Fprintf(&out, "%s | %s | %s\n", growth.Line(one.Language, 40), growth.Line(one.Title, 100), growth.Line(one.Short, 200))
		}
		out.WriteString("Give a language for its full description and its video.\n")
		return out.String(), nil
	}
	if in < 0 {
		return nil, growth.Refuse("The store has no listing in %s. Call listing without a language for those that there are.", a.Language)
	}
	one := all.Listings[in]
	fmt.Fprintf(&out, "Title: %s\nShort description: %s\nVideo: %s\nFull description:\n%s\n", growth.Line(one.Title, 200), growth.Line(one.Short, 400), growth.Line(one.Video, 300), one.Full)
	if a.Type != "" {
		found := imagesOf(images)
		fmt.Fprintf(&out, "%d of %s, each as its ID and where to see it:\n", len(found), a.Type)
		for _, one := range found {
			fmt.Fprintf(&out, "%s | %s\n", growth.Line(one.ID, 200), growth.Line(one.URL, 400))
		}
	}
	return out.String(), nil
}

// How many characters Google takes in a listing.
const (
	mostTitle = 30
	mostShort = 80
	mostFull  = 4000
)

// updateListing changes what the store says of an app in one language, and whom its users write to.
func updateListing(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a struct {
		App      string  `json:"app"`
		Language string  `json:"language"`
		Title    *string `json:"title"`
		Short    *string `json:"short_description"`
		Full     *string `json:"full_description"`
		Video    *string `json:"video"`
		Email    *string `json:"contact_email"`
		Phone    *string `json:"contact_phone"`
		Website  *string `json:"contact_website"`
		Default  *string `json:"default_language"`
		commits
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	fill := func(from map[string]*string) map[string]any {
		out := map[string]any{}
		for name, v := range from {
			if v != nil {
				out[name] = *v
			}
		}
		return out
	}
	texts := fill(map[string]*string{"title": a.Title, "shortDescription": a.Short, "fullDescription": a.Full, "video": a.Video})
	details := fill(map[string]*string{"contactEmail": a.Email, "contactPhone": a.Phone, "contactWebsite": a.Website, "defaultLanguage": a.Default})
	for name, most := range map[string]int{"title": mostTitle, "shortDescription": mostShort, "fullDescription": mostFull} {
		text, _ := texts[name].(string)
		if n := utf8.RuneCountInString(text); n > most {
			return none, growth.Refuse("%s has %d characters, and Google takes %d.", name, n, most)
		}
	}
	switch {
	case len(texts)+len(details) == 0:
		return none, growth.Refuse("Say what to change: a title, a description or a video with its language, or a contact.")
	case len(texts) > 0 && a.Language == "":
		return none, growth.Refuse("Say in language whose listing you change, such as en-US.")
	}
	p := planning(run, q)
	var calls []*growth.Call
	add := func(id string, path map[string]string, body map[string]any) error {
		if len(body) == 0 {
			return nil
		}
		path["packageName"], path["editId"] = a.App, noEdit
		call, err := catalog.New(inPublisher+id, path, nil, body)
		if call, _, err = p.h.made(call, err); err == nil {
			calls = append(calls, call)
		}
		return err
	}
	if err := add("edits.listings.patch", map[string]string{"language": a.Language}, texts); err != nil {
		return none, err
	}
	if err := add("edits.details.patch", map[string]string{}, details); err != nil {
		return none, err
	}
	to := ""
	if len(calls) > 1 {
		to = "change the store listing in " + a.Language + " and the contact details"
	}
	return p.commit(ctx, a.App, a.commits, to, func(edit string) ([]step, error) {
		steps, err := p.steps(ctx, calls, edit)
		for i := range steps {
			if err == nil && steps[i].fresh {
				err = p.adds(&steps[i])
			}
			published(&steps[i])
		}
		return steps, err
	})
}

// adds makes the change of a listing that is not there yet one that puts it there. Google's patch is
// of one that is.
func (p planner) adds(s *step) error {
	if s.call.Op.ID != inPublisher+"edits.listings.patch" {
		return nil
	}
	body := maps.Clone(s.call.Body)
	body["language"] = s.call.Path["language"]
	call, err := catalog.New(inPublisher+"edits.listings.update", s.call.Path, nil, body)
	if call, _, err = p.h.made(call, err); err != nil {
		return err
	}
	s.call, s.does = call, "add a store listing in "+s.call.Path["language"]
	s.change.To = s.does
	return nil
}

// published moves a full description out of the fields of a change, which are cut, to its text,
// which an administrator reads whole.
func published(s *step) {
	i := slices.IndexFunc(s.change.Fields, func(f module.PlanField) bool { return f.Label == "fullDescription" })
	if i < 0 || s.change.Fields[i].After == "" {
		return
	}
	s.change.Text, s.change.AtMost = s.change.Fields[i].After, mostFull
	s.change.Fields[i].After = ""
	if s.change.Fields[i].Before == "" {
		s.change.Fields = slices.Delete(s.change.Fields, i, i+1)
	}
}

// updateImages adds and removes pictures of one kind in one language.
func updateImages(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a struct {
		App      string        `json:"app"`
		Language string        `json:"language"`
		Type     string        `json:"image_type"`
		Upload   []module.File `json:"upload"`
		Remove   []string      `json:"remove"`
		All      bool          `json:"remove_all"`
		commits
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	switch {
	case !slices.Contains(pictures, a.Type):
		return none, growth.Refuse("image_type is one of %s.", strings.Join(pictures, ", "))
	case a.All && len(a.Remove) > 0:
		return none, growth.Refuse("Give remove, or remove_all, and not both.")
	case !a.All && len(a.Upload)+len(a.Remove) == 0:
		return none, growth.Refuse("Say which pictures to upload or to remove.")
	case len(a.Upload)+len(a.Remove) > mostPictures:
		return none, growth.Refuse("That is %d pictures, and %d are the most at once.", len(a.Upload)+len(a.Remove), mostPictures)
	}
	p := planning(run, q)
	asks := func(id, picture string) (*growth.Call, error) {
		path := map[string]string{"packageName": a.App, "editId": noEdit, "language": a.Language, "imageType": a.Type}
		if picture != "" {
			path["imageId"] = picture
		}
		call, err := catalog.New(inPublisher+id, path, nil, nil)
		call, _, err = p.h.made(call, err)
		return call, err
	}
	list, err := asks("edits.images.deleteall", "")
	if err != nil {
		return none, err
	}
	return p.commit(ctx, a.App, a.commits, "change "+a.Type+" in "+a.Language, func(edit string) ([]step, error) {
		was, _, err := before(ctx, p.play, list, edit)
		if err != nil {
			return nil, err
		}
		there := imagesOf(was)
		// One change for an administrator to read, and a write for each picture.
		change := module.PlanChange{About: a.Type + " in " + a.Language, To: "change them", Fields: []module.PlanField{{
			Name: "pictures", Before: fmt.Sprint(len(there)), After: fmt.Sprint(len(there) - len(a.Remove) + len(a.Upload))}}}
		var steps []step
		add := func(call *growth.Call) {
			steps = append(steps, step{call: call, class: call.Op.Class, does: doing(call), judged: judged(call, was)})
		}
		gone := func(one image) {
			change.Fields = append(change.Fields, module.PlanField{Name: fmt.Sprintf("removed_%d", len(change.Fields)), Label: "Removes", Before: one.ID + ", SHA-256 " + one.SHA256})
		}
		if a.All && len(there) > 0 {
			change.Fields[0].After = fmt.Sprint(len(a.Upload))
			for _, one := range there {
				if len(change.Fields)+len(a.Upload) < 40 {
					gone(one)
				}
			}
			add(list)
		}
		for _, id := range a.Remove {
			i := slices.IndexFunc(there, func(one image) bool { return one.ID == id })
			if i < 0 {
				return nil, growth.Refuse("There is no picture %s among the %s in %s. The tool listing says which there are.", growth.Line(id, 80), a.Type, a.Language)
			}
			call, err := asks("edits.images.delete", id)
			if err != nil {
				return nil, err
			}
			gone(there[i])
			there = slices.Delete(there, i, i+1)
			add(call)
		}
		for i, f := range a.Upload {
			call, err := asks("edits.images.upload", "")
			if err == nil {
				err = sends(call, f, fmt.Sprintf("args.upload[%d]", i))
			}
			if err != nil {
				return nil, err
			}
			change.Fields = append(change.Fields, module.PlanField{Name: fmt.Sprintf("added_%d", i+1), Label: "Adds", After: fileOf(f)})
			add(call)
		}
		if len(steps) == 0 {
			return nil, growth.Refuse("There is no picture among the %s in %s, and there is nothing to change.", a.Type, a.Language)
		}
		steps[0].change = change
		return steps, nil
	})
}

const mostPictures = 20
