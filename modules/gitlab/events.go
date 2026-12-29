package main

import (
	"context"
	"encoding/json"

	"github.com/crewlet/integrations/sdk/go/module"
)

// issueOpened says who wrote the text of an issue that opens: whoever opened it.
//
// GITLAB SENDS THE SAME EVENT FOR ONE THAT SOMEBODY MOVES to another project. That one keeps its
// first author and their text, and whoever moved it is the one who acts. So a text is nobody's where
// the two are not one, and where it was changed before, which anybody may have done.
func issueOpened(_ context.Context, _ *module.Run, q module.FetchQuestion) (module.FetchAnswer, error) {
	var d struct {
		User struct {
			ID       json.Number `json:"id"`
			Username string      `json:"username"`
		} `json:"user"`
		Issue struct {
			Author  json.Number `json:"author_id"`
			Changed string      `json:"last_edited_at"`
		} `json:"object_attributes"`
	}
	if err := json.Unmarshal(q.Delivery.Body, &d); err != nil {
		return module.FetchAnswer{}, err
	}
	var out struct {
		Writer string `json:"writer,omitempty"`
	}
	if d.User.ID != "" && d.User.ID == d.Issue.Author && d.Issue.Changed == "" {
		out.Writer = d.User.Username
	}
	return module.FetchAnswer{Fetched: out}, nil
}
