package play

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	mostReply   = 350
	mostReplies = 10
	mostReviews = 100
	usualPage   = 20

	// mostText is how much one answer has. The engine cuts one after 24,000 characters.
	mostText = 22_000
)

// review is one as Google has it: what the customer wrote last, and what the company did.
type review struct {
	ID       string `json:"reviewId"`
	Author   string `json:"authorName"`
	Comments []struct {
		User *struct {
			Text     string `json:"text"`
			Original string `json:"originalText"`
			Stars    int    `json:"starRating"`
			Language string `json:"reviewerLanguage"`
			Device   string `json:"device"`
			Version  string `json:"appVersionName"`
			At       moment `json:"lastModified"`
		} `json:"userComment"`
		Developer *struct {
			Text string `json:"text"`
			At   moment `json:"lastModified"`
		} `json:"developerComment"`
	} `json:"comments"`
}

type moment struct {
	Seconds string `json:"seconds"`
}

func (m moment) String() string {
	n, err := strconv.ParseInt(m.Seconds, 10, 64)
	if err != nil {
		return ""
	}
	return time.Unix(n, 0).UTC().Format("2006-01-02 15:04 UTC")
}

// reviews lists those of the last days, each with the answer that it has.
func reviews(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		App      string  `json:"app"`
		Language string  `json:"translate_to"`
		Limit    float64 `json:"limit"`
		Page     string  `json:"page"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	limit := int(a.Limit)
	switch {
	case limit == 0:
		limit = usualPage
	case limit < 0 || limit > mostReviews:
		return nil, growth.Refuse("limit is 1 to %d.", mostReviews)
	}
	query := url.Values{"maxResults": {strconv.Itoa(limit)}}
	if a.Language != "" {
		query.Set("translationLanguage", a.Language)
	}
	if a.Page != "" {
		query.Set("token", a.Page)
	}
	call, err := catalog.New(inPublisher+"reviews.list", map[string]string{"packageName": a.App}, query, nil)
	if call, _, err = held(q.Question, q.Agent).made(call, err); err != nil {
		return nil, err
	}
	var got struct {
		Reviews []review `json:"reviews"`
		Pages   struct {
			Next string `json:"nextPageToken"`
		} `json:"tokenPagination"`
	}
	if err = growth.Make(ctx, run.HTTP(asAgent), call, &got); err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	if len(got.Reviews) == 0 {
		return "Google has no review with a text from the last 7 days. The report reviews/ has older ones.", nil
	}
	var out strings.Builder
	for i, one := range got.Reviews {
		text := one.text()
		if out.Len()+len(text) > mostText {
			fmt.Fprintf(&out, "%d more of this page are too long to stand here. Ask for it again with a limit of %d.\n", len(got.Reviews)-i, max(i, 1))
			return out.String(), nil
		}
		out.WriteString(text)
	}
	if next := got.Pages.Next; next != "" {
		fmt.Fprintf(&out, "There are more: go on with page %s\n", next)
	}
	return out.String(), nil
}

func (r review) text() string {
	var out strings.Builder
	fmt.Fprintf(&out, "Review %s by %s\n", growth.Line(r.ID, 200), growth.Line(r.Author, 100))
	for _, one := range r.Comments {
		if u := one.User; u != nil {
			fmt.Fprintf(&out, "%d of 5 stars, %s, in %s, version %s on %s\n%s\n", u.Stars, u.At, growth.Line(u.Language, 40), growth.Line(u.Version, 60), growth.Line(u.Device, 60), growth.Line(u.Text, 4000))
			if u.Original != "" {
				fmt.Fprintf(&out, "As they wrote it: %s\n", growth.Line(u.Original, 4000))
			}
		}
		if d := one.Developer; d != nil {
			fmt.Fprintf(&out, "Your reply, %s: %s\n", d.At, growth.Line(d.Text, 1000))
		}
	}
	out.WriteString("\n")
	return out.String()
}

// reply answers reviews, each with a text of its own.
func reply(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a struct {
		App     string   `json:"app"`
		Replies []string `json:"replies"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	if n := len(a.Replies); n == 0 || n > mostReplies {
		return none, growth.Refuse("Give 1 to %d replies.", mostReplies)
	}
	p := planning(run, q)
	var ids []string
	var calls []*growth.Call
	for _, one := range a.Replies {
		id, text, is := strings.Cut(one, "=")
		id, text = strings.TrimSpace(id), strings.TrimSpace(text)
		switch n := utf8.RuneCountInString(text); {
		case !is || !growth.IsID(id) || n == 0 || slices.Contains(ids, id):
			return none, growth.Refuse("In replies stands each review once, as its ID, a = and your text.")
		case n > mostReply:
			return none, growth.Refuse("The reply to %s has %d characters, and Google takes %d.", id, n, mostReply)
		}
		call, err := catalog.New(inPublisher+"reviews.reply", map[string]string{"packageName": a.App, "reviewId": id}, nil, map[string]any{"replyText": text})
		if call, _, err = p.h.made(call, err); err != nil {
			return none, err
		}
		ids, calls = append(ids, id), append(calls, call)
	}
	act := growth.Act{Call: calls[0], To: fmt.Sprintf("reply to %d reviews", len(calls)) + where(a.App), Account: module.PlanAccount{ID: a.App, Name: a.App}, Class: growth.Public,
		Notes: []string{calls[0].Op.Why}}
	if len(calls) == 1 {
		act.To, act.Target = "reply to a review"+where(a.App), ids[0]
	}
	var writes []module.PlanWrite
	var all []review
	for i, call := range calls {
		var is review
		if err := growth.Do(ctx, p.play, http.MethodGet, call.Resource(), nil, &is); err != nil {
			if growth.Came(err, module.OutcomeGone) {
				return none, growth.Refuse("%s has no review %s.", a.App, ids[i])
			}
			return none, growth.Told(err, catalog.At)
		}
		all = append(all, is)
		text, _ := call.Body["replyText"].(string)
		change := module.PlanChange{About: "Review " + ids[i], Text: text, AtMost: mostReply}
		for _, one := range is.Comments {
			if one.User != nil {
				change.Answers = module.PlanQuote{Excerpt: one.User.Text, Rating: one.User.Stars, Author: is.Author}
			}
			if one.Developer != nil {
				change.Fields = []module.PlanField{{Name: "reply", Label: "The reply that it has", Before: one.Developer.Text}}
				if one.Developer.Text == text {
					return none, growth.Refuse("The review %s has this reply already.", ids[i])
				}
			}
		}
		act.Changes = append(act.Changes, change)
		req, err := call.Request(ctx)
		if err != nil {
			return none, err
		}
		writes = append(writes, module.PlanWrite{To: "reply to the review " + ids[i], As: call.Op.As, Request: req})
	}
	act.Judged = all
	plan, err := catalog.Plan(ctx, q.Tool, act)
	if err != nil {
		return none, err
	}
	plan.Writes, plan.Each = writes, len(writes) > 1
	return plan, nil
}
