package moduletest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The most that a question about the company's pages asks for, and that its answer has. What
// is over it is not taken: half a list is no list.
const (
	mostSought = 400 // bytes of what an agent looks for
	mostFound  = 15
	mostText   = 64 << 10 // bytes of one page
	maxAbove   = 50
	mostListed = 1000
	mostRead   = 20
)

// wiki is an app that keeps the company's pages.
type wiki struct{ By string }

// SearchPages asks for the pages that a text is best found in, as this agent, or as the
// company where agent is "". Within are the keys of the spaces to search, and none is every
// one that the agent can read.
func (e *Engine) SearchPages(agent, text string, within ...string) ([]module.FoundPage, error) {
	e.t.Helper()
	switch {
	case e.def.Jobs.Knowledge == nil:
		return nil, errNoWiki
	case strings.TrimSpace(text) == "":
		return nil, errors.New("the engine does not search for nothing")
	case len(text) > mostSought:
		return nil, fmt.Errorf("these are %d bytes to look for, and the most is %d", len(text), mostSought)
	case agent == "" && len(within) == 0:
		return nil, errors.New("the engine searches as the company only in the spaces that the company names: what its account can read is not for every agent")
	}
	asks := map[string]any{"text": text, "most": mostFound}
	if len(within) > 0 {
		asks["within"] = capitals(within)
	}
	var r *run
	if agent == "" {
		var err error
		if r, _, err = e.looksAs("knowledge_search", 30*time.Second, asks); err != nil {
			return nil, err
		}
	} else {
		if _, err := e.turnedOn(agent); err != nil {
			return nil, err
		}
		about, err := e.about(agent)
		if err != nil {
			return nil, err
		}
		asks["agent"] = about
		r = &run{Engine: e, do: "knowledge_search", about: []string{agent}, alone: true, within: 30 * time.Second, memory: &e.memory}
	}
	pages, err := pagesOf[module.FoundPage](e, r, asks)
	if err != nil {
		return nil, err
	}
	if len(pages) > mostFound {
		return nil, untaken("it has %d pages, and was asked for %d", len(pages), mostFound)
	}
	for i := range pages {
		p := &pages[i]
		p.Title, p.Space, p.URL = e.shown(p.Title, maxFact), e.shown(p.Space, maxFact), e.link(p.URL)
		switch {
		case !isName(p.ID):
			return nil, untaken("it has a page whose id is %.120q", p.ID)
		case p.Title == "":
			return nil, untaken("the page %s has no title", p.ID)
		case len(p.Text) > mostText:
			return nil, untaken("the page %s has %d bytes of text, and the most is %d: hand over its beginning", p.ID, len(p.Text), mostText)
		case len(p.Above) > maxAbove:
			return nil, untaken("the page %s is under %d others, and the most is %d", p.ID, len(p.Above), maxAbove)
		case len(within) > 0 && !slices.ContainsFunc(within, is(p.Space)):
			e.t.Logf("no agent is shown the page %s: it is in the space %q, which was not searched", p.ID, p.Space)
		}
		for i := range p.Above {
			p.Above[i] = e.shown(p.Above[i], maxFact)
		}
	}
	return pages, nil
}

// ListPages asks for every page of a space, as the engine does for the one that the company's
// tool skills are in.
func (e *Engine) ListPages(space string) (module.KnowledgePagesAnswer, error) {
	e.t.Helper()
	var none module.KnowledgePagesAnswer
	switch {
	case e.def.Jobs.Knowledge == nil:
		return none, errNoWiki
	case strings.TrimSpace(space) == "":
		return none, errors.New("the engine lists the pages of one space, and always names it")
	}
	asks := map[string]any{"space": capitals([]string{space})[0]}
	r, _, err := e.looksAs("knowledge_pages", time.Minute, asks)
	if err != nil {
		return none, err
	}
	var answer struct {
		module.KnowledgePagesAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(asks, &answer); err != nil {
		return none, err
	}
	switch {
	case answer.Refused != nil:
		return none, e.refused(answer.Refused)
	case answer.Over:
		return module.KnowledgePagesAnswer{Over: true}, nil
	case answer.Pages == nil:
		return none, untaken("it has no pages: list all that the space has, or none in an empty list")
	case len(answer.Pages) > mostListed:
		return none, untaken("it lists %d pages, and the most is %d: say over", len(answer.Pages), mostListed)
	}
	seen := map[string]bool{}
	for i := range answer.Pages {
		p := &answer.Pages[i]
		p.Title = e.shown(p.Title, maxFact)
		switch {
		case !isName(p.ID):
			return none, untaken("it lists a page whose id is %.120q", p.ID)
		case seen[p.ID]:
			return none, untaken("it lists the page %s twice", p.ID)
		case p.Version != "" && !isName(p.Version):
			return none, untaken("the version of the page %s is %.120q", p.ID, p.Version)
		}
		seen[p.ID] = true
	}
	return answer.KnowledgePagesAnswer, nil
}

// ReadPages asks for what these pages say, and gives them in the order of their ids.
func (e *Engine) ReadPages(ids ...string) ([]module.WikiPage, error) {
	e.t.Helper()
	switch {
	case e.def.Jobs.Knowledge == nil:
		return nil, errNoWiki
	case len(ids) == 0:
		return nil, errors.New("the engine does not read no page")
	case len(ids) > mostRead:
		return nil, fmt.Errorf("these are %d pages, and one question has %d at the most", len(ids), mostRead)
	}
	asks := map[string]any{"ids": ids, "most": mostText}
	r, _, err := e.looksAs("knowledge_read", time.Minute, asks)
	if err != nil {
		return nil, err
	}
	pages, err := pagesOf[module.WikiPage](e, r, asks)
	if err != nil {
		return nil, err
	}
	read := map[string]module.WikiPage{}
	for _, p := range pages {
		_, twice := read[p.ID]
		p.Title = e.shown(p.Title, maxFact)
		switch {
		case !slices.Contains(ids, p.ID) || twice:
			return nil, untaken("it has the page %.120q, which was not asked for, or is there twice", p.ID)
		case p.Gone:
		case p.Space == "" || len([]rune(p.Space)) > maxFact || inLine(p.Space) != p.Space:
			return nil, untaken("it does not say in which space the page %s is", p.ID)
		case p.Version != "" && !isName(p.Version):
			return nil, untaken("the version of the page %s is %.120q", p.ID, p.Version)
		case len(p.Text) > mostText:
			return nil, untaken("the page %s has %d bytes of text, and the most is %d: say over, and leave the text out", p.ID, len(p.Text), mostText)
		}
		read[p.ID] = p
	}
	all := make([]module.WikiPage, len(ids))
	for i, id := range ids {
		p, has := read[id]
		if !has {
			return nil, untaken("it leaves out the page %s: say gone where it is there no more", id)
		}
		all[i] = p
	}
	return all, nil
}

// Spaces asks which of these spaces the wiki has, as the engine does for those in the
// company's settings while it keeps its pages there. It answers with the ones that are there.
func (e *Engine) Spaces(keys ...string) ([]string, error) {
	e.t.Helper()
	if e.def.Jobs.Knowledge == nil {
		return nil, errNoWiki
	}
	var answer struct {
		Spaces  []string        `json:"spaces"`
		Refused *module.Refused `json:"refused"`
	}
	return e.there("space", "knowledge_spaces", keys, &answer, func() ([]string, *module.Refused) { return answer.Spaces, answer.Refused })
}

var errNoWiki = errors.New("the definition has no jobs.knowledge, so the engine asks nothing about pages")

// pagesOf has the program answer with a list of pages.
func pagesOf[P any](e *Engine, r *run, asks map[string]any) ([]P, error) {
	var answer struct {
		Pages   []P             `json:"pages"`
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(asks, &answer); err != nil {
		return nil, err
	}
	if answer.Refused != nil {
		return nil, e.refused(answer.Refused)
	}
	if answer.Pages == nil {
		return nil, untaken("it has no pages: hand over those that there are, or none in an empty list")
	}
	return answer.Pages, nil
}

// capitals are keys as the engine asks about them.
func capitals(keys []string) []string {
	all := make([]string, len(keys))
	for i, key := range keys {
		all[i] = strings.ToUpper(strings.TrimSpace(key))
	}
	return all
}

// is tells a key from others, in any case.
func is(key string) func(string) bool {
	return func(other string) bool { return strings.EqualFold(strings.TrimSpace(other), key) }
}
