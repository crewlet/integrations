package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Knowledge answers for the company's pages, where the definition has `jobs.knowledge`: the
// app is a wiki, and the company keeps there what it knows.
//
// THE ENGINE KEEPS NO COPY OF A PAGE. It searches the app each time an agent does, and reads
// the pages of one space, which the company keeps the instructions for its agents' tools in
// (its tool skills). An agent reads and writes any other page with the module's own tools.
//
// WHAT AN ADMINISTRATOR PUBLISHES, a folder of Markdown, the engine has written page by page
// with the company's account: Pages finds the one with a title, and Write changes it or makes
// a new one. Neither is asked of a program that looks as the agents.
//
// A space is its key, as the company writes it in its settings, in capital letters. A
// [*Refused] is that whoever is asked as may not see it, or that it is not there. AN EMPTY
// LIST IS SOMETHING ELSE: nobody wrote anything down, or the space has no page.
type Knowledge struct {
	// Search finds the pages that a text is best found in, the best first. An agent waits for
	// it, thirty seconds at the most.
	Search func(ctx context.Context, run *Run, q KnowledgeSearchQuestion) ([]FoundPage, error)

	// Pages lists every page of a space, or those with a title or a label, without their
	// texts. One that it leaves out is taken from every agent, or made a second time, so an
	// error is better than a list that may lack some.
	Pages func(ctx context.Context, run *Run, q KnowledgePagesQuestion) (KnowledgePagesAnswer, error)

	// Read reads some pages, and says of each what became of it.
	Read func(ctx context.Context, run *Run, q KnowledgeReadQuestion) ([]WikiPage, error)

	// Spaces says which of these spaces there are, by their keys. One that it leaves out is a
	// problem that a person puts right.
	Spaces func(ctx context.Context, run *Run, q KnowledgeSpacesQuestion) ([]string, error)

	// Write changes the page with q.ID, or makes a new one where there is no id. Where
	// somebody saved the page since q.Version it writes nothing, and its error is
	// [ErrPageMoved].
	Write func(ctx context.Context, run *Run, q KnowledgeWriteQuestion) (WrittenPage, error)

	// Delete takes a page away, to the app's trash where it has one. One that is there no
	// more is no error.
	Delete func(ctx context.Context, run *Run, q KnowledgeDeleteQuestion) error
}

// ErrPageMoved is a page that somebody saved since the version it was to be written over.
var ErrPageMoved = errors.New("somebody saved the page since this version")

// KnowledgeSearchQuestion asks for the pages that a text is best found in.
type KnowledgeSearchQuestion struct {
	Question

	// Agent is whose account searches, and nil for the company's. What it may not read is
	// not found, so every request has to be signed with something of the agent's.
	Agent *Agent `json:"agent,omitempty"`

	// Agents are those to look as where Agent is nil, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`

	// Text is what an agent looks for: words, and no query in the app's own language. It has
	// 400 bytes at the most.
	Text string `json:"text"`

	// Within are the spaces to search. Without any, it is every one that the agent's account
	// can read, and there is always one where Agent is nil.
	Within []string `json:"within,omitempty"`

	// Most is how many pages are wanted.
	Most int `json:"most"`
}

// FoundPage is one page that a search found.
type FoundPage struct {
	ID string `json:"id"`

	// Space is the key of the space it is in. A page without one is left out where the
	// company said which spaces are searched.
	Space string `json:"space,omitempty"`

	Title string `json:"title"`
	URL   string `json:"url,omitempty"`

	// Text is what the page says, or the part of it that the app shows, in 64 KiB at the
	// most. An agent is shown the piece of it where its words are. Leave it out where it
	// costs a request for each page.
	Text string `json:"text,omitempty"`

	// Above are the titles of the pages it is under, the outermost first, 50 at the most.
	Above []string `json:"above,omitempty"`
}

// KnowledgePagesQuestion asks for every page of a space, or for those alone that have one of
// the Titles, or that carry the Label. It has never both.
type KnowledgePagesQuestion struct {
	Question

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`

	Space string `json:"space"`

	// Titles are 50 at the most, and in any case. A page whose title is only like one of
	// them is not listed: it would be written over.
	Titles []string `json:"titles,omitempty"`
	Label  string   `json:"label,omitempty"`
}

// KnowledgePagesAnswer is all of them, or that they are more than 1,000: Over, and no Pages.
type KnowledgePagesAnswer struct {
	Pages []ListedPage `json:"pages,omitempty"`
	Over  bool         `json:"over,omitempty"`
}

// ListedPage is one page of a space.
type ListedPage struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`

	// Version is any text that is another one after every edit of the page. A page with the
	// same version and title as before is not read again. Leave it out where the app can't
	// promise that.
	Version string `json:"version,omitempty"`
}

// KnowledgeReadQuestion asks for what these pages say.
type KnowledgeReadQuestion struct {
	Question

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`

	// IDs are 20 at the most, and Most is how many bytes of text each may have.
	IDs  []string `json:"ids"`
	Most int      `json:"most"`
}

// WikiPage is a page as it is now, or what became of it.
type WikiPage struct {
	ID      string `json:"id"`
	Space   string `json:"space,omitempty"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`

	// Text is what the page says, as Markdown. A block of code keeps its lines as they are:
	// a tool skill's head may stand in one.
	Text string `json:"text,omitempty"`

	// Gone is that it is there no more, or in the trash. Over is that it says more than was
	// asked for: its Text is left out then, and its Space is said.
	Gone bool `json:"gone,omitempty"`
	Over bool `json:"over,omitempty"`
}

// KnowledgeSpacesQuestion asks which of these spaces the wiki has.
type KnowledgeSpacesQuestion struct {
	Question

	// Keys are what the company wrote, a hundred at the most.
	Keys []string `json:"keys"`

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`
}

// KnowledgeWriteQuestion has a page written with the company's account.
type KnowledgeWriteQuestion struct {
	Question

	// ID is the page to change, as it was at Version, and nothing for a new one. HAVE THE APP
	// ITSELF COMPARE THE VERSION where it can: somebody may save the page in between.
	ID      string `json:"id,omitempty"`
	Version string `json:"version,omitempty"`

	// Space is where a new page is made, and Under the id of the one it goes under, if any.
	// A page that is there has neither: it stays where it is.
	Space string `json:"space,omitempty"`
	Under string `json:"under,omitempty"`

	Title string `json:"title"`

	// Text is what the page says from now on, as Markdown, 512 KiB at the most. A tool
	// skill's begins with a block of code, whose lines have to stay as they are.
	Text string `json:"text"`

	// Labels are added to those that the page has, and none is taken from it. They are 20 at
	// the most.
	Labels []string `json:"labels,omitempty"`
}

// WrittenPage is a page once it is written.
type WrittenPage struct {
	// ID is the page's, the same as the question's where that had one.
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	URL     string `json:"url,omitempty"`

	// Labels are those of the question's that the page carries now. One that the app didn't
	// take is left out and costs no page. An app without labels has none.
	Labels []string `json:"labels,omitempty"`
}

// KnowledgeDeleteQuestion has a page taken away with the company's account.
type KnowledgeDeleteQuestion struct {
	Question
	ID string `json:"id"`
}

func (k *Knowledge) ask(ctx context.Context, run *Run, do string, question json.RawMessage) ([]byte, error) {
	switch do {
	case "knowledge_search":
		return ask(ctx, run, do, question, listed("pages", k.Search))
	case "knowledge_pages":
		return ask(ctx, run, do, question, allOrOver(k.Pages))
	case "knowledge_read":
		return ask(ctx, run, do, question, listed("pages", k.Read))
	case "knowledge_spaces":
		return ask(ctx, run, do, question, listed("spaces", k.Spaces))
	case "knowledge_write":
		return ask(ctx, run, do, question, orMoved(k.Write))
	case "knowledge_delete":
		return ask(ctx, run, do, question, orNothing(k.Delete))
	}
	return nil, fmt.Errorf("the program has no answer to %q", do)
}

// listed is a handler with its list under a name, as an answer has it: an empty one where it
// found nothing, since an answer without a list is none, and nothing beside a refusal.
func listed[Q, A any](name string, handler func(context.Context, *Run, Q) ([]A, error)) func(context.Context, *Run, Q) (map[string][]A, error) {
	if handler == nil {
		return nil
	}
	return func(ctx context.Context, run *Run, q Q) (map[string][]A, error) {
		all, err := handler(ctx, run, q)
		switch {
		case err != nil:
			return map[string][]A{}, err
		case all == nil:
			all = []A{}
		}
		return map[string][]A{name: all}, nil
	}
}

// orMoved is a handler that says of a page that somebody saved since, as an answer has it,
// that it was not written.
func orMoved(handler func(context.Context, *Run, KnowledgeWriteQuestion) (WrittenPage, error)) func(context.Context, *Run, KnowledgeWriteQuestion) (any, error) {
	if handler == nil {
		return nil
	}
	return func(ctx context.Context, run *Run, q KnowledgeWriteQuestion) (any, error) {
		page, err := handler(ctx, run, q)
		switch {
		case errors.Is(err, ErrPageMoved):
			return map[string]string{"not_made": "moved"}, nil
		case err != nil:
			return struct{}{}, err
		}
		return page, nil
	}
}

// orNothing is a handler whose answer says nothing.
func orNothing[Q any](handler func(context.Context, *Run, Q) error) func(context.Context, *Run, Q) (struct{}, error) {
	if handler == nil {
		return nil
	}
	return func(ctx context.Context, run *Run, q Q) (struct{}, error) { return struct{}{}, handler(ctx, run, q) }
}

// allOrOver is a handler with the one or the other in its answer.
func allOrOver(handler func(context.Context, *Run, KnowledgePagesQuestion) (KnowledgePagesAnswer, error)) func(context.Context, *Run, KnowledgePagesQuestion) (map[string]any, error) {
	if handler == nil {
		return nil
	}
	return func(ctx context.Context, run *Run, q KnowledgePagesQuestion) (map[string]any, error) {
		answer, err := handler(ctx, run, q)
		switch {
		case err != nil:
			return map[string]any{}, err
		case answer.Over:
			return map[string]any{"over": true}, nil
		case answer.Pages == nil:
			return map[string]any{"pages": []ListedPage{}}, nil
		}
		return map[string]any{"pages": answer.Pages}, nil
	}
}
