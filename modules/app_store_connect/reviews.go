package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// mostReplies is how many replies one call has: as many as an administrator reads
	// before they allow them.
	mostReplies = 10

	// replyLimit is how many characters Apple takes of a reply.
	replyLimit = 5970

	fewReviews = 50
)

// reviewed is a customer's review as Apple shows it.
type reviewed struct {
	ID         string `json:"id"`
	Attributes struct {
		Rating    int    `json:"rating"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		Nickname  string `json:"reviewerNickname"`
		Territory string `json:"territory"`
		Created   string `json:"createdDate"`
	} `json:"attributes"`
	Relationships struct {
		Response struct {
			Data *ref `json:"data"`
		} `json:"response"`
	} `json:"relationships"`
}

// answered is the team's reply to a review.
type answered struct {
	ID         string `json:"id"`
	Attributes struct {
		Body  string `json:"responseBody"`
		State string `json:"state"`
	} `json:"attributes"`
}

// review is one as an agent reads it, without the name of who wrote it.
type review struct {
	ID         string `json:"id"`
	Rating     int    `json:"rating"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Territory  string `json:"territory"`
	Created    string `json:"created"`
	Reply      string `json:"reply,omitempty"`
	ReplyState string `json:"reply_state,omitempty"`
}

type reviewPage struct {
	App        string   `json:"app"`
	Reviews    []review `json:"reviews"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

// reviews reads those of one app, newest first.
func reviews(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		App       string   `json:"app"`
		Rating    *float64 `json:"rating"`
		Territory string   `json:"territory"`
		Replied   *bool    `json:"replied"`
		Limit     *float64 `json:"limit"`
		Cursor    string   `json:"cursor"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	query := url.Values{"sort": {"-createdDate"}, "include": {"response"}}
	limit := fewReviews
	if a.Limit != nil {
		if limit = int(*a.Limit); limit < 1 || limit > apple.Page {
			return nil, refuse("limit is 1 to %d.", apple.Page)
		}
	}
	if a.Rating != nil {
		if *a.Rating < 1 || *a.Rating > 5 || *a.Rating != float64(int(*a.Rating)) {
			return nil, refuse("rating is 1 to 5.")
		}
		query.Set("filter[rating]", strconv.Itoa(int(*a.Rating)))
	}
	if a.Territory != "" {
		query.Set("filter[territory]", a.Territory)
	}
	if a.Replied != nil {
		query.Set("exists[publishedResponse]", strconv.FormatBool(*a.Replied))
	}
	if a.Cursor != "" {
		query.Set("cursor", a.Cursor)
	}
	d := deskOf(ctx, run, q.Agent, q.Now)
	defer d.done(ctx)
	op, _ := apple.Find("apps_customerReviews_getToManyRelated")
	if err := d.may(op); err != nil {
		return nil, err
	}
	if err := d.spare(ctx); err != nil {
		return nil, err
	}
	if _, err := d.mine(ctx, a.App); err != nil {
		return nil, err
	}
	for ; ; limit = max(1, limit/2) {
		query.Set("limit", strconv.Itoa(limit))
		page, err := d.reviewsOf(ctx, a.App, query)
		if err != nil {
			return nil, told(err)
		}
		// Halved until it fits: a cut page would lose the reviews behind its cursor.
		if text, err := json.Marshal(page); err != nil || len(text) <= piece || limit == 1 {
			return page, err
		}
	}
}

func (d *desk) reviewsOf(ctx context.Context, app string, query url.Values) (*reviewPage, error) {
	var doc struct {
		Data     []reviewed `json:"data"`
		Included []answered `json:"included"`
		Links    next       `json:"links"`
	}
	if err := d.get(ctx, "/v1/apps/"+url.PathEscape(app)+"/customerReviews", query, &doc); err != nil {
		return nil, err
	}
	out := &reviewPage{App: app, Reviews: []review{}, NextCursor: doc.Links.cursor()}
	for _, r := range doc.Data {
		d.found.put(ref{"customerReviews", r.ID}, app)
		one := review{ID: r.ID, Rating: r.Attributes.Rating, Title: r.Attributes.Title, Body: r.Attributes.Body,
			Territory: r.Attributes.Territory, Created: r.Attributes.Created}
		if to := r.Relationships.Response.Data; to != nil {
			if i := slices.IndexFunc(doc.Included, func(a answered) bool { return a.ID == to.ID }); i >= 0 {
				one.Reply, one.ReplyState = doc.Included[i].Attributes.Body, doc.Included[i].Attributes.State
			}
		}
		out.Reviews = append(out.Reviews, one)
	}
	return out, nil
}

// reply plans replies to reviews of one app, each a request of its own.
func reply(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a struct {
		App     string   `json:"app"`
		Replies []string `json:"replies"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	if len(a.Replies) < 1 || len(a.Replies) > mostReplies {
		return none, refuse("replies has 1 to %d of them.", mostReplies)
	}
	d := deskOf(ctx, run, q.Agent, q.Now)
	defer d.done(ctx)
	op, _ := apple.Find("customerReviewResponses_createInstance")
	if err := d.may(op); err != nil {
		return none, err
	}
	in, err := d.mine(ctx, a.App)
	if err != nil {
		return none, err
	}
	plan := module.PlanAnswer{
		Class: module.ClassPublic, Account: module.PlanAccount{ID: in.ID, Name: in.Name}, Each: true,
		To: fmt.Sprintf("reply to %d reviews of %s", len(a.Replies), in),
	}
	if len(a.Replies) == 1 {
		plan.To = "reply to a review of " + in.String()
	}
	seen := map[string]bool{}
	for i, one := range a.Replies {
		id, text, _ := strings.Cut(one, ":")
		id, text = strings.TrimSpace(id), strings.TrimSpace(text)
		switch n := utf8.RuneCountInString(text); {
		case !isID(id):
			return none, refuse("Reply %d does not begin with a review's ID and a colon.", i+1)
		case seen[id]:
			return none, refuse("Review %s has two replies here, and Apple keeps one.", id)
		case n == 0 || n > replyLimit:
			return none, refuse("Reply %d has %d characters, and Apple takes 1 to %d.", i+1, n, replyLimit)
		}
		seen[id] = true
		change, err := d.replies(ctx, in, id, text)
		if err != nil {
			return none, err
		}
		write, err := replyWith(ctx, id, text)
		if err != nil {
			return none, err
		}
		plan.Changes, plan.Writes = append(plan.Changes, change), append(plan.Writes, write)
	}
	return plan, nil
}

// replies is one reply beside the review that it answers, which has to be one of the app's.
func (d *desk) replies(ctx context.Context, in app, id, text string) (module.PlanChange, error) {
	of := ref{"customerReviews", id}
	p := placing{&desk{api: d.api, scope: []string{in.ID}, found: d.found}, []named{{ref: of}}}
	app, err := p.appOf(ctx, of)
	if err != nil && !errors.Is(err, errElsewhere) {
		return module.PlanChange{}, told(err)
	}
	if err != nil || app != in.ID {
		return module.PlanChange{}, refuse("%s is no review of %s, as far as can be found. Read it with the tool reviews first.", id, in)
	}
	var doc struct {
		Data     reviewed   `json:"data"`
		Included []answered `json:"included"`
	}
	if err := d.get(ctx, "/v1/customerReviews/"+url.PathEscape(id), url.Values{"include": {"response"}}, &doc); err != nil {
		return module.PlanChange{}, told(err)
	}
	r := doc.Data.Attributes
	change := module.PlanChange{
		About: "Review " + id, To: "reply to it", Text: text, AtMost: replyLimit,
		Answers: module.PlanQuote{Excerpt: strings.TrimSpace(r.Title + "\n" + r.Body), Rating: r.Rating, Author: r.Nickname},
	}
	if r.Territory != "" {
		change.About += ", " + r.Territory
	}
	if len(doc.Included) > 0 && doc.Included[0].Attributes.Body != "" {
		change.Fields = []module.PlanField{{Name: "reply_now", Label: "The reply it takes the place of", Before: doc.Included[0].Attributes.Body}}
	}
	return change, nil
}

func replyWith(ctx context.Context, id, text string) (module.PlanWrite, error) {
	body, err := json.Marshal(map[string]any{"data": map[string]any{
		"type": "customerReviewResponses", "attributes": map[string]any{"responseBody": text},
		"relationships": map[string]any{"review": map[string]any{"data": ref{"customerReviews", id}}},
	}})
	if err != nil {
		return module.PlanWrite{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/v1/customerReviewResponses", bytes.NewReader(body))
	if err != nil {
		return module.PlanWrite{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	return module.PlanWrite{To: "reply to review " + inLine(id, 128), As: "agent", Request: req, Answer: map[string]string{"state": "data.attributes.state"}}, nil
}
