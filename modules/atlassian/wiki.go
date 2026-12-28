package main

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// wiki is Confluence as the place where the company keeps its pages. An agent searches as
// itself, and all else is done as the administrator.
var wiki = module.Knowledge{Search: findPages, Pages: listPages, Read: readPages, Spaces: spacesThere, Write: writePage, Delete: deletePage}

// asCompany is the site for a question of the company's, as its administrator.
func asCompany(ctx context.Context, run *module.Run, q module.Question) (*site, *confluence, error) {
	s, _, err := opened(ctx, run, q)
	if err != nil {
		return nil, nil, err
	}
	return s, &confluence{api: s.api}, nil
}

// closed is err as what a person can do about it, where the company's pages are what the
// administrator was refused.
func (s *site) closed(err error) error {
	no := denied(err)
	if no == nil || no.name != s.name || no.outcome == module.OutcomeRefused {
		return s.refused(err)
	}
	return &module.Refused{
		Said:   s.name + " did not do it" + no.reason(),
		Remedy: "Correct the space's key, or let the administrator whose API token the Atlassian connection has work in that space",
	}
}

// placesThere are those of keys that the product shows its administrator.
func placesThere(ctx context.Context, run *module.Run, q module.Question, keys []string) ([]string, error) {
	s, at, err := opened(ctx, run, q)
	if err != nil {
		return nil, err
	}
	_, missing, err := s.called(ctx, at, keys)
	if err != nil {
		return nil, s.refused(err)
	}
	return slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return slices.Contains(missing, key) }), nil
}

func projectsThere(ctx context.Context, run *module.Run, q module.ProjectsQuestion) ([]string, error) {
	return placesThere(ctx, run, q.Question, q.Keys)
}

func spacesThere(ctx context.Context, run *module.Run, q module.KnowledgeSpacesQuestion) ([]string, error) {
	return placesThere(ctx, run, q.Question, q.Keys)
}

// words is a text to look for, as CQL takes one between quotes. What means something to the
// search there is a space, and AND, OR and NOT are words like any other.
func words(text string) string {
	text = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`+-&|!(){}[]^"~*?:\/`, r) {
			return ' '
		}
		return r
	}, text)
	all := strings.Fields(text)
	for i, word := range all {
		if slices.Contains([]string{"AND", "OR", "NOT"}, word) {
			all[i] = strings.ToLower(word)
		}
	}
	return strings.Join(all, " ")
}

func findPages(ctx context.Context, run *module.Run, q module.KnowledgeSearchQuestion) ([]module.FoundPage, error) {
	text := words(q.Text)
	if text == "" {
		return nil, nil
	}
	cql := `type = page AND text ~ "` + text + `"`
	if len(q.Within) > 0 {
		cql = `space IN ("` + strings.Join(q.Within, `","`) + `") AND ` + cql
	}
	var a api
	said := answered
	if q.Agent != nil {
		a = atGateway(run, q.Question)
	} else {
		s, _, err := asCompany(ctx, run, q.Question)
		if err != nil {
			return nil, err
		}
		a, said = s.api, s.closed
	}
	var found struct {
		Results []struct {
			Content struct {
				ID    string `json:"id"`
				Title string `json:"title"`
				Space struct {
					Key string `json:"key"`
				} `json:"space"`
				Above []struct {
					Title string `json:"title"`
				} `json:"ancestors"`
			} `json:"content"`
			Excerpt string `json:"excerpt"`
			URL     string `json:"url"`
		} `json:"results"`
	}
	path := confluenceV1 + "/search?expand=content.space,content.ancestors&limit=" + strconv.Itoa(q.Most) + "&cql=" + url.QueryEscape(cql)
	if err := a.get(ctx, path, &found); err != nil {
		return nil, said(err)
	}
	var out []module.FoundPage
	for _, r := range found.Results {
		if r.Content.ID == "" {
			continue
		}
		p := module.FoundPage{
			ID: r.Content.ID, Title: unmarked(r.Content.Title), Text: unmarked(r.Excerpt), URL: opensAt(q.Base, r.URL),
			Space: cmp.Or(r.Content.Space.Key, spaceIn(r.URL)),
		}
		for _, above := range r.Content.Above {
			p.Above = append(p.Above, above.Title)
		}
		out = append(out, p)
	}
	return out, nil
}

// opensAt is the address of a page whose link Confluence gives without its beginning.
func opensAt(base module.Values, link string) string {
	if link == "" {
		return ""
	}
	return addressOf(base) + "/wiki" + link
}

// spaceIn is the space's key in the link to one of its pages. What is found has it there where
// Confluence says nothing more of the space.
func spaceIn(link string) string {
	rest, has := strings.CutPrefix(link, "/spaces/")
	if !has {
		return ""
	}
	key, _, _ := strings.Cut(rest, "/")
	key, _ = url.PathUnescape(key)
	return key
}

// mostListed is how many pages the engine reads of a space.
const mostListed = 1000

func (p page) listed() module.ListedPage {
	return module.ListedPage{ID: p.ID, Title: p.Title, Version: strconv.Itoa(p.Version.Number)}
}

func listPages(ctx context.Context, run *module.Run, q module.KnowledgePagesQuestion) (answer module.KnowledgePagesAnswer, err error) {
	s, c, err := asCompany(ctx, run, q.Question)
	if err != nil {
		return answer, err
	}
	at, err := c.space(ctx, q.Space)
	if err != nil {
		return answer, s.closed(err)
	}
	var found []page
	switch {
	case q.Label != "":
		found, err = c.labelled(ctx, at.ID, q.Label)
	case len(q.Titles) > 0:
		found, err = c.titled(ctx, at.ID, q.Titles)
	default:
		found, answer.Over, err = c.all(ctx, at.ID)
	}
	if err != nil {
		return module.KnowledgePagesAnswer{}, s.closed(err)
	}
	if answer.Over {
		return answer, nil
	}
	for _, p := range found {
		answer.Pages = append(answer.Pages, p.listed())
	}
	return answer, nil
}

// ofSpace is the listing of a space's pages. WITHOUT A STATUS it has the archived ones too.
func ofSpace(id string) string { return confluenceAPI + "/spaces/" + url.PathEscape(id) + "/pages" }

const nowThere = "&status=current"

// all is every page of a space, or that they are more than the engine reads.
func (c *confluence) all(ctx context.Context, space string) (found []page, over bool, err error) {
	read := 0
	found, err = pages(func(cursor string) ([]page, string, error) {
		some, next, failed := rowsAt[page](ctx, c.api, ofSpace(space), nowThere, cursor)
		if read += len(some); read > mostListed {
			over, next = true, ""
		}
		return some, next, failed
	})
	return found, over, err
}

// titled are the pages with one of these titles. Confluence doesn't say how it compares them,
// so one that is only like it is left out here.
func (c *confluence) titled(ctx context.Context, space string, titles []string) ([]page, error) {
	found := make([][]page, len(titles))
	err := each(titles, func(i int, title string) error {
		some, err := rows[page](ctx, c.api, ofSpace(space), nowThere+"&title="+url.QueryEscape(title))
		found[i] = slices.DeleteFunc(some, func(p page) bool { return !strings.EqualFold(p.Title, title) })
		return err
	})
	return once(slices.Concat(found...)), err
}

// once is each page a single time: two titles may differ in their capitals alone.
func once(all []page) []page {
	seen := map[string]bool{}
	return slices.DeleteFunc(all, func(p page) bool {
		was := seen[p.ID]
		seen[p.ID] = true
		return was
	})
}

// labelled are the pages of a space with that label. THEY ARE LISTED AND NOT SEARCHED FOR: what
// was labelled a moment ago is not in the search yet.
func (c *confluence) labelled(ctx context.Context, space, label string) ([]page, error) {
	labels, err := rows[struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}](ctx, c.api, confluenceAPI+"/spaces/"+url.PathEscape(space)+"/content/labels", "")
	if err != nil {
		return nil, err
	}
	var found []page
	for _, l := range labels {
		if !strings.EqualFold(l.Name, label) {
			continue
		}
		some, err := rows[page](ctx, c.api, confluenceAPI+"/labels/"+url.PathEscape(l.ID)+"/pages", "&space-id="+url.QueryEscape(space))
		if err != nil {
			return nil, err
		}
		found = append(found, some...)
	}
	return once(slices.DeleteFunc(found, func(p page) bool { return p.Status != "" && p.Status != "current" })), nil
}

// joined are these ids as the listings of version 2 take several.
func joined(ids []string) string {
	all := make([]string, len(ids))
	for i, id := range ids {
		all[i] = url.QueryEscape(id)
	}
	return strings.Join(all, ",")
}

func readPages(ctx context.Context, run *module.Run, q module.KnowledgeReadQuestion) ([]module.WikiPage, error) {
	s, c, err := asCompany(ctx, run, q.Question)
	if err != nil {
		return nil, err
	}
	found, err := rows[page](ctx, c.api, confluenceAPI+"/pages", nowThere+"&body-format=storage&id="+joined(q.IDs))
	if err != nil {
		return nil, s.closed(err)
	}
	keys, err := c.keysOf(ctx, found)
	if err != nil {
		return nil, s.closed(err)
	}
	var out []module.WikiPage
	for _, id := range q.IDs {
		i := slices.IndexFunc(found, func(p page) bool { return p.ID == id })
		if i < 0 || keys[found[i].Space] == "" { // a space that went meanwhile took its pages along
			out = append(out, module.WikiPage{ID: id, Gone: true})
			continue
		}
		p := found[i]
		text, _, err := toMarkdown(p.Body.Storage.Value)
		if err != nil {
			return nil, fmt.Errorf("the page %s: %w", id, err)
		}
		is := module.WikiPage{ID: id, Space: keys[p.Space], Title: p.Title, Version: strconv.Itoa(p.Version.Number), Text: text}
		if len(text) > q.Most {
			is.Text, is.Over = "", true
		}
		out = append(out, is)
	}
	return out, nil
}

// keysOf are the keys of the spaces that these pages are in, by their ids.
func (c *confluence) keysOf(ctx context.Context, all []page) (map[string]string, error) {
	var ids []string
	for _, p := range all {
		if !slices.Contains(ids, p.Space) {
			ids = append(ids, p.Space)
		}
	}
	keys := map[string]string{}
	if len(ids) == 0 {
		return keys, nil
	}
	spaces, err := rows[space](ctx, c.api, confluenceAPI+"/spaces", "&ids="+joined(ids))
	for _, s := range spaces {
		keys[s.ID] = s.Key
	}
	return keys, err
}

func writePage(ctx context.Context, run *module.Run, q module.KnowledgeWriteQuestion) (none module.WrittenPage, err error) {
	s, c, err := asCompany(ctx, run, q.Question)
	if err != nil {
		return none, err
	}
	body, err := written(q.Text)
	if err != nil {
		return none, err
	}
	var is page
	if q.ID == "" {
		is, err = c.create(ctx, q.Space, q.Under, q.Title, body)
	} else {
		is, err = c.replace(ctx, q.ID, q.Version, q.Title, body)
	}
	if err != nil {
		return none, s.closed(err)
	}
	return module.WrittenPage{
		ID: is.ID, Version: strconv.Itoa(is.Version.Number), URL: opensAt(q.Base, is.Links.Web), Labels: c.label(ctx, is.ID, q.Labels),
	}, nil
}

// create makes a page in a space, under another one or at its top.
func (c *confluence) create(ctx context.Context, space, under, title string, body map[string]string) (made page, err error) {
	at, err := c.space(ctx, space)
	if err != nil {
		return made, err
	}
	sent := map[string]any{"spaceId": at.ID, "status": "current", "title": title, "body": body}
	if under != "" {
		sent["parentId"] = under
	}
	return made, c.call(ctx, http.MethodPost, confluenceAPI+"/pages", sent, &made)
}

// replace writes a page over the version that was read. CONFLUENCE TAKES THE NEXT NUMBER ALONE,
// so what somebody saved in between is never lost. Its documentation has no answer for that
// case, so after any no the page itself says whether it moved.
func (c *confluence) replace(ctx context.Context, id, version, title string, body map[string]string) (page, error) {
	number, err := strconv.Atoi(version)
	if err != nil {
		return page{}, fmt.Errorf("the page %s has no version %q", id, version)
	}
	path := confluenceAPI + "/pages/" + url.PathEscape(id)
	is := page{ID: id}
	is.Version.Number = number + 1
	err = c.call(ctx, http.MethodPut, path, map[string]any{
		"id": id, "status": "current", "title": title, "version": map[string]any{"number": number + 1}, "body": body,
	}, &is)
	if err == nil {
		return is, nil
	}
	var now page
	if no := c.get(ctx, path, &now); gone(no) || no == nil && now.Version.Number != number {
		return page{}, module.ErrPageMoved
	}
	return page{}, err
}

// label gives a page these labels, and says which it has. ONE THAT IS NOT TAKEN COSTS NO PAGE,
// and neither do the others with it: Confluence refuses all that come with it.
func (c *confluence) label(ctx context.Context, id string, labels []string) []string {
	give := func(some []string) error {
		var sent []map[string]string
		for _, l := range some {
			sent = append(sent, map[string]string{"prefix": "global", "name": l})
		}
		return c.call(ctx, http.MethodPost, confluenceV1+"/content/"+url.PathEscape(id)+"/label", sent, nil)
	}
	if len(labels) == 0 || give(labels) == nil {
		return labels
	}
	var has []string
	for _, l := range labels {
		if give([]string{l}) == nil {
			has = append(has, l)
		}
	}
	return has
}

func deletePage(ctx context.Context, run *module.Run, q module.KnowledgeDeleteQuestion) error {
	s, c, err := asCompany(ctx, run, q.Question)
	if err != nil {
		return err
	}
	if err := c.call(ctx, http.MethodDelete, confluenceAPI+"/pages/"+url.PathEscape(q.ID), nil, nil); err != nil && !gone(err) {
		return s.closed(err)
	}
	return nil
}
