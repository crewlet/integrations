package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// What an agent reads of a call is 24,000 characters at the most, so what is said about it
// comes first, and the oldest messages are what is left out.
const (
	mostText = 22_000
	mostOne  = 8_000 // of one message
)

// readChannel reads the newest messages of a channel.
func readChannel(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var args struct {
		Channel string  `json:"channel"`
		Count   float64 `json:"count"`
		Before  string  `json:"before"`
	}
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return nil, err
	}
	slack := apiOf(run, "agent")
	if person := args.Channel; strings.HasPrefix(person, "U") || strings.HasPrefix(person, "W") {
		var err error
		if args.Channel, err = slack.directWith(ctx, person); err != nil {
			return nil, no(err, "show your direct messages")
		}
		if args.Channel == "" {
			return "You and " + person + " have not written to each other alone.", nil
		}
	}
	query := url.Values{"channel": {args.Channel}, "limit": {strconv.Itoa(counted(args.Count, 30))}}
	if args.Before != "" {
		query.Set("latest", args.Before)
	}
	var got listing
	var me identity
	err := together(
		func() error { return slack.get(ctx, "conversations.history", query, &got) },
		func() (err error) { me, err = whoIs(ctx, run); return err },
	)
	if err != nil {
		return nil, no(err, "show the channel "+args.Channel)
	}
	said := slices.DeleteFunc(got.Messages, func(m message) bool { return !m.said() })
	slices.Reverse(said)
	if len(said) == 0 {
		return "Nobody has written in " + args.Channel + nothingBefore(args.Before) + ".", nil
	}
	out := told(said, me, names(ctx, run, q.Now.Format(time.DateOnly), said))
	about := fmt.Sprintf("The newest %s in %s%s, the oldest of them first.", messages(len(out)), args.Channel, nothingBefore(args.Before))
	if got.More || len(out) < len(said) {
		about += " For older ones, give before as " + out[0].id + "."
	}
	return written(about, out), nil
}

func nothingBefore(id string) string {
	if id == "" {
		return ""
	}
	return " before " + id
}

// directWith is the channel in which the agent and a person write to each other alone, and
// empty where there is none.
func (a api) directWith(ctx context.Context, person string) (channel string, err error) {
	_, err = pages(ctx, a, "users.conversations", url.Values{"types": {"im"}, "limit": {"1000"}}, 5, func(p channels) {
		for _, c := range p.Channels {
			if c.User == person {
				channel = c.ID
			}
		}
	})
	return channel, err
}

// readThread reads a thread's first message and its newest answers.
func readThread(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var args struct {
		Channel string  `json:"channel"`
		Thread  string  `json:"thread"`
		Count   float64 `json:"count"`
	}
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return nil, err
	}
	slack := apiOf(run, "agent")
	var (
		said  []message
		older int
		short bool
		me    identity
	)
	err := together(
		func() (err error) {
			said, older, short, err = slack.thread(ctx, args.Channel, args.Thread, 1+counted(args.Count, 100))
			return err
		},
		func() (err error) { me, err = whoIs(ctx, run); return err },
	)
	if err != nil {
		return nil, no(err, "show the thread "+args.Thread)
	}
	if len(said) == 0 {
		return "There is nothing in this thread.", nil
	}
	first := said[:1]
	out := told(said[1:], me, names(ctx, run, q.Now.Format(time.DateOnly), said))
	about := "The thread " + args.Thread + " in " + args.Channel + ": its first message and "
	if older += len(said) - 1 - len(out); older > 0 {
		about += fmt.Sprintf("the newest %s, with %d left out between them.", answers(len(out)), older)
	} else {
		about += answers(len(out)) + "."
	}
	if short {
		about += " THE NEWEST ARE MISSING: the thread is too long to be read to its end. Read the channel for them."
	}
	return written(about, append(told(first, me, names(ctx, run, q.Now.Format(time.DateOnly), first)), out...)), nil
}

// counted is how many messages are asked for, with this many where nobody said.
func counted(asked float64, without int) int {
	if asked < 1 {
		return without
	}
	return int(min(asked, aPage))
}

func messages(n int) string { return some(n, "message") }

func answers(n int) string { return some(n, "answer") }

func some(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// one is a message as an agent reads it.
type one struct{ id, text string }

// told are messages as an agent reads them, the newest of them where there is no room for all.
func told(all []message, me identity, called map[string]string) (out []one) {
	room := mostText
	for _, m := range slices.Backward(all) {
		text := m.told(me, called)
		if room -= len([]rune(text)); room < 0 && len(out) > 0 {
			break
		}
		out = append(out, one{m.ID, text})
	}
	slices.Reverse(out)
	return out
}

func (m message) told(me identity, called map[string]string) string {
	var out strings.Builder
	by := m.by()
	fmt.Fprintf(&out, "[%s] %s, ", m.ID, when(m.ID))
	switch name := cmp.Or(called[by], m.Username); {
	case by != "" && slices.Contains(me.also(), by):
		out.WriteString("you")
	case name != "" && by != "":
		out.WriteString(name + " (" + by + ")")
	default:
		out.WriteString(cmp.Or(name, by, "somebody"))
	}
	text := []rune(m.text())
	if left := len(text) - mostOne; left > 0 {
		text = append(text[:mostOne], []rune(fmt.Sprintf("… (%d characters more)", left))...)
	}
	words := mentioned.ReplaceAllStringFunc(string(text), func(mark string) string {
		if name := called[mentioned.FindStringSubmatch(mark)[1]]; name != "" {
			return mark + " (" + name + ")"
		}
		return mark
	})
	if words != "" {
		out.WriteString(":\n" + words)
	}
	if len(m.Files) > 0 {
		out.WriteString("\nFiles: " + strings.Join(m.files(), "; "))
	}
	if m.Answers > 0 {
		out.WriteString("\n" + answers(m.Answers) + " in its thread")
	}
	return out.String()
}

// written is all of it, with what it is about before it.
func written(about string, all []one) string {
	out := []string{about}
	for _, m := range all {
		out = append(out, m.text)
	}
	return strings.Join(out, "\n\n")
}

// when is the time in a message's ID.
func when(id string) string {
	whole, _, _ := strings.Cut(id, ".")
	seconds, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return "at some time"
	}
	return time.Unix(seconds, 0).UTC().Format("2006-01-02 15:04 UTC")
}
