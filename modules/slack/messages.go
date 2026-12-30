package main

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"

	"github.com/crewlet/integrations/sdk/go/module"
)

// message is one as Slack lists it, in a channel or in a thread.
type message struct {
	ID          string `json:"ts"` // when it was written, which is also what it is called by
	Thread      string `json:"thread_ts"`
	Subtype     string `json:"subtype"`
	Hidden      bool   `json:"hidden"`
	User        string `json:"user"`
	BotID       string `json:"bot_id"`
	Username    string `json:"username"` // what a webhook or a workflow calls itself
	Text        string `json:"text"`
	Answers     int    `json:"reply_count"`
	Files       []file `json:"files"`
	Attachments []struct {
		Fallback string `json:"fallback"`
		Author   string `json:"author_name"`
	} `json:"attachments"`
}

// said is whether somebody said it. Slack tells of who came, of a new topic and the like in
// messages too. The definition's events have the same subtypes.
func (m message) said() bool {
	return !m.Hidden && slices.Contains([]string{"", "file_share", "thread_broadcast", "bot_message"}, m.Subtype)
}

// by is the account that wrote it, as the definition's events name one.
func (m message) by() string { return cmp.Or(m.User, m.BotID) }

// forwarded is whether a person has said nothing in it and only passed on somebody else's message,
// which is an attachment then. The definition's first three events are of these.
func (m message) forwarded() bool {
	return m.User != "" && m.BotID == "" && m.Text == "" && len(m.Attachments) > 0
}

func (m message) text() string {
	if m.Text != "" || len(m.Attachments) == 0 {
		return m.Text
	}
	return m.Attachments[0].Fallback
}

func (m message) files() []string {
	all := make([]string, len(m.Files))
	for i, f := range m.Files {
		all[i] = f.called()
	}
	return all
}

// listing is a page of messages.
type listing struct {
	page
	Messages []message `json:"messages"`
	More     bool      `json:"has_more"`
}

const (
	aPage     = 200 // messages on a page, which is as many as Slack advises
	mostPages = 15  // of a thread. Slack takes some 50 of these calls a minute
)

// thread is what was said in one: its first message and the newest after that, most of them
// together, and how many are left out between the two. It is short where the newest are missing.
//
// SLACK LISTS A THREAD FROM ITS START, so its end is found only by reading all of it.
func (a api) thread(ctx context.Context, channel, id string, most int) (all []message, older int, short bool, err error) {
	seen := map[string]bool{}
	short, err = pages(ctx, a, "conversations.replies", url.Values{"channel": {channel}, "ts": {id}, "limit": {strconv.Itoa(aPage)}}, mostPages, func(p listing) {
		for _, m := range p.Messages {
			if seen[m.ID] || !m.said() {
				continue // Each page has the first message again.
			}
			seen[m.ID] = true
			all = append(all, m)
			if len(all) > max(most, 2) {
				all = slices.Delete(all, 1, 2)
				older++
			}
		}
	})
	if err != nil && len(all) > 0 && ctx.Err() != nil {
		short, err = true, nil // There was no time for the rest.
	}
	return all, older, short, err
}

// chatThread is what was said where the agent was woken.
func chatThread(ctx context.Context, run *module.Run, q module.ChatThreadQuestion) (module.ChatThreadAnswer, error) {
	all, older, short, err := apiOf(run, "agent").thread(ctx, q.Channel, q.Thread, q.Most)
	if err != nil {
		return module.ChatThreadAnswer{}, no(err, "show the thread")
	}
	answer := module.ChatThreadAnswer{Older: older, Short: short}
	for _, m := range all {
		one := module.ChatMessage{ID: m.ID, By: m.by(), Text: m.text(), Files: m.files()}
		switch {
		case m.forwarded():
			// NO ACCOUNT'S: who passed it on didn't write it, and who wrote it didn't say it here.
			one.By, one.Name = "", m.Attachments[0].Author
		case one.By == "":
			one.Name = m.Username
		}
		answer.Messages = append(answer.Messages, one)
	}
	return answer, nil
}
