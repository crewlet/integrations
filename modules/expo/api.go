package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// graphql is the one address of Expo's API.
const graphql = "https://api.expo.dev/graphql"

// api is Expo's API, its requests signed as one of the definition's auths.
type api struct{ http *http.Client }

// fault is an answer of Expo's that is not the one asked for.
type fault struct {
	op      string
	outcome module.Outcome
	code    string // Expo's own word for it, empty where it gave none
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("Expo did not answer %s (%s): %s", f.op, cmp.Or(f.code, string(f.outcome)), cmp.Or(f.said, "it gave no reason"))
}

// said is whether err is an answer of Expo's that came to one of these.
func said(err error, outcomes ...module.Outcome) bool {
	f, ok := errors.AsType[*fault](err)
	if !ok {
		return false
	}
	for _, o := range outcomes {
		if f.outcome == o {
			return true
		}
	}
	return false
}

// ask sends the query named op, one of those the definition lists as reads, and decodes
// its data into out.
//
// EACH QUERY NAMES EVERY FIELD IT IS SENT, so a build's credentials, its environment and
// its artifacts are never asked for.
func (a api) ask(ctx context.Context, op, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"operationName": op, "query": "query " + op + query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, graphql, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var answer struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				ErrorCode string `json:"errorCode"`
				Code      string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	unread := json.NewDecoder(resp.Body).Decode(&answer)
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		f := &fault{op: op, outcome: outcome}
		var words []string
		for _, e := range answer.Errors {
			f.code = cmp.Or(f.code, e.Extensions.ErrorCode, e.Extensions.Code)
			if e.Message != "" {
				words = append(words, e.Message)
			}
		}
		f.said = strings.Join(words, "; ")
		return f
	}
	switch {
	case unread != nil:
		return fmt.Errorf("reading Expo's answer to %s: %w", op, unread)
	case len(answer.Data) == 0 || string(answer.Data) == "null":
		return fmt.Errorf("no data in Expo's answer to %s", op)
	}
	if err := json.Unmarshal(answer.Data, out); err != nil {
		return fmt.Errorf("reading Expo's answer to %s: %w", op, err)
	}
	return nil
}
