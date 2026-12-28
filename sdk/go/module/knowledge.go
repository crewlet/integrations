package module

import (
	"context"
	"encoding/json"
	"fmt"
)

// Knowledge answers for the company's pages, where the definition has `jobs.knowledge`: the
// app is a wiki, and the company keeps there what it knows.
//
// THE ENGINE KEEPS NO COPY OF A PAGE. It searches the app each time an agent does, and reads
// the pages of one space, which the company keeps the instructions for its agents' tools in
// (its tool skills). An agent reads and writes any other page with the module's own tools.
//
// A space is its key, as the company writes it in its settings, in capital letters. A
// [*Refused] is that whoever is asked as may not see it, or that it is not there. AN EMPTY
// LIST IS SOMETHING ELSE: nobody wrote anything down, or the space has no page.
type Knowledge struct {
	// Search finds the pages that a text is best found in, the best first. An agent waits for
	// it, thirty seconds at the most.
	Search func(ctx context.Context, run *Run, q KnowledgeSearchQuestion) ([]FoundPage, error)

	// Pages lists every page of a space, without their texts. One that it leaves out is taken
	// from every agent, so an error is better than a list that may lack some.
	Pages func(ctx context.Context, run *Run, q KnowledgePagesQuestion) (KnowledgePagesAnswer, error)

	// Read reads some pages, and says of each what became of it.
	Read func(ctx context.Context, run *Run, q KnowledgeReadQuestion) ([]WikiPage, error)

	// Spaces says which of these spaces there are, by their keys. One that it leaves out is a
	// problem that a person puts right.
	Spaces func(ctx context.Context, run *Run, q KnowledgeSpacesQuestion) ([]string, error)
}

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

// KnowledgePagesQuestion asks for every page of a space.
type KnowledgePagesQuestion struct {
	Question

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`

	Space string `json:"space"`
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
