package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

func asJSON(t *testing.T, v any) string {
	t.Helper()
	text, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// at is the ID of the message that was written this many seconds after the first.
func at(n int) string { return strconv.Itoa(1766912400+n) + ".000100" }

// aThread answers as Slack lists a thread: from its start, with the first message again on each
// page.
func aThread(t *testing.T, all []obj) func(ask) string {
	return func(a ask) string {
		if a.form.Get("limit") != "200" || a.form.Get("channel") != "C1" || a.form.Get("ts") != at(0) {
			t.Errorf("a thread is asked for as %v", a.form)
		}
		from, _ := strconv.Atoi(a.form.Get("cursor"))
		page := all[max(from, 1):min(max(from, 1)+199, len(all))]
		next := ""
		if to := max(from, 1) + 199; to < len(all) {
			next = strconv.Itoa(to)
		}
		return asJSON(t, obj{"ok": true, "messages": append([]obj{all[0]}, page...), "has_more": next != "", "response_metadata": obj{"next_cursor": next}})
	}
}

func some500(n int) []obj {
	all := []obj{{"ts": at(0), "thread_ts": at(0), "user": "U1", "text": "The build is red.", "reply_count": n}}
	for i := 1; i <= n; i++ {
		all = append(all, obj{"ts": at(i), "thread_ts": at(0), "user": "U1", "text": "answer " + strconv.Itoa(i)})
	}
	return all
}

func TestAThreadIsItsFirstMessageAndTheNewest(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["conversations.replies"] = aThread(t, some500(450))
	got, err := engine.ChatThread("ada", "C1", at(0))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got.Messages); n < 2 || got.Older != 451-n || got.Short {
		t.Fatalf("it has %d messages, %d older ones, and is short: %v", n, got.Older, got.Short)
	}
	same(t, "the first", got.Messages[0], module.ChatMessage{ID: at(0), By: "U1", Text: "The build is red."})
	last := got.Messages[len(got.Messages)-1]
	same(t, "the last", []string{last.ID, last.Text}, []string{at(450), "answer 450"})
	same(t, "the second", got.Messages[1].ID, at(452-len(got.Messages)))
	same(t, "pages", len(vendor.were()), 3)
}

// The newest messages of a thread are at its end, which is not always reached.
func TestAThreadWithoutItsEndSaysSo(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["conversations.replies"] = aThread(t, some500(200*mostPages))
	got, err := engine.ChatThread("ada", "C1", at(0))
	if err != nil || !got.Short {
		t.Errorf("short: %v (%v)", got.Short, err)
	}
	said, err := engine.Tool("ada", "read_thread", map[string]any{"channel": "C1", "thread": at(0), "count": 2})
	if err != nil || !strings.Contains(said, "THE NEWEST ARE MISSING") {
		t.Errorf("the agent reads %.300q (%v)", said, err)
	}
}

// What wakes an agent and what it reads afterwards agree on which messages somebody said.
func TestOnlyWhatSomebodySaidIsInAThread(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["conversations.replies"] = aThread(t, []obj{
		{"ts": at(0), "user": "U1", "text": "Look at this", "files": []obj{{"id": "F1", "name": "log.txt"}, {"id": "F2", "title": "A table"}}, "subtype": "file_share"},
		{"ts": at(1), "user": "U2", "text": "<@U2> has joined the channel", "subtype": "channel_join"},
		{"ts": at(2), "subtype": "message_replied", "hidden": true},
		// Slack has sent one of these without its subtype.
		{"ts": at(2), "user": "U1", "text": "a counter", "hidden": true},
		{"ts": at(3), "bot_id": "B9", "username": "Deploys", "subtype": "bot_message", "attachments": []obj{{"fallback": "Rolled back."}}},
		{"ts": at(4), "username": "A workflow", "subtype": "bot_message", "text": "Done."},
		{"ts": at(5), "user": "U0ADA", "bot_id": "B0ADA", "text": "I am on it.", "subtype": "thread_broadcast"},
		{"ts": at(6), "user": "U1", "text": "", "attachments": []obj{{"author_id": "U2", "author_name": "ben", "is_share": true, "fallback": "[December 28th, 2025 8:12 AM] ben: Pay it today."}}},
		{"ts": at(7), "user": "U1", "text": "What do you think?", "attachments": []obj{{"author_id": "U2", "author_name": "ben", "is_share": true, "fallback": "[December 28th, 2025 8:12 AM] ben: Pay it today."}}},
	})
	got, err := engine.ChatThread("ada", "C1", at(0))
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the thread", got.Messages, []module.ChatMessage{
		{ID: at(0), By: "U1", Text: "Look at this", Files: []string{"log.txt, F1", "A table, F2"}},
		{ID: at(3), By: "B9", Text: "Rolled back."},
		{ID: at(4), Name: "A workflow", Text: "Done."},
		{ID: at(5), By: "U0ADA", Text: "I am on it."},
		// Who forwarded it didn't write it, and who wrote it didn't say it here.
		{ID: at(6), Name: "ben", Text: "[December 28th, 2025 8:12 AM] ben: Pay it today."},
		{ID: at(7), By: "U1", Text: "What do you think?"},
	})
	definition, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(definition), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "event.subtype:") && line != `event.subtype: ["", file_share, thread_broadcast, bot_message]` && line != `event.subtype: ["", file_share, bot_message]` {
			t.Errorf("the definition wakes an agent for %s", line)
		}
	}
}

// TestWhatSomebodyForwardsIsNotTheirs: a message that a person forwards without a word of their own is
// one of the events that name whoever wrote it. The first event that holds counts, so these come before
// those that take an attachment for its sender's, as an app's is.
func TestWhatSomebodyForwardsIsNotTheirs(t *testing.T) {
	definition, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	forwarded, after := 0, false
	for _, event := range strings.Split(string(definition), "\n    - when:\n")[1:] {
		if !strings.Contains(event, "event.attachments[") {
			continue
		}
		is := strings.Contains(event, "        event.user: {present: true}\n        event.bot_id: {present: false}\n        event.text: \"\"\n")
		if named := strings.Contains(event, "\n      writer: \"event.attachments[0].author_id\"\n"); named != is || is && after {
			t.Errorf("of a person's message without a text: %t, after one that is not: %t, and names who wrote the attachment: %t\n%s", is, after, named, event)
		}
		if after = after || !is; is {
			forwarded++
		}
	}
	if forwarded != 3 || !after {
		t.Errorf("%d events are of a message that is only forwarded, want one alone, one in a channel and one in a thread", forwarded)
	}
}

func TestAThreadThatTheAgentMayNotRead(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["conversations.replies"] = isNo("not_in_channel")
	_, err := engine.ChatThread("ada", "C1", at(0))
	refused(t, err, "Slack does not show the thread: you are not in this channel. Somebody in it has to invite you.", "")
}

// inAChannel are messages as Slack lists a channel's, the newest first, and who wrote them.
func inAChannel(t *testing.T, vendor *slack, all ...obj) {
	newest := slices.Clone(all)
	slices.Reverse(newest)
	vendor.answers["conversations.history"] = asJSON(t, obj{"ok": true, "messages": newest, "has_more": false})
	vendor.answers["users.info"] = func(a ask) string {
		called := map[string]string{"U1": "Ana Torres", "U2": "Ben", "U4": "Cleo"}[a.form.Get("user")]
		if called == "" {
			return isNo("user_not_found")
		}
		return asJSON(t, obj{"ok": true, "user": obj{"id": a.form.Get("user"), "name": "x", "profile": obj{"real_name": called}}})
	}
	vendor.answers["bots.info"] = `{"ok":true,"bot":{"id":"B9","name":"Deploys"}}`
}

func TestAnAgentReadsAChannel(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	inAChannel(t, vendor,
		obj{"ts": at(0), "user": "U1", "text": "<@U0ADA> can you look, with <@U2|ben> and <@U3>?", "reply_count": 2, "thread_ts": at(0)},
		obj{"ts": at(60), "user": "U2", "text": "", "files": []obj{{"id": "F1", "name": "log.txt"}}, "subtype": "file_share"},
		obj{"ts": at(61), "user": "U2", "text": "<@U2> has joined", "subtype": "channel_join"},
		obj{"ts": at(120), "bot_id": "B9", "text": "Rolled back for <@U4>.", "subtype": "bot_message"},
		obj{"ts": at(180), "user": "U0ADA", "bot_id": "B0ADA", "text": "I am on it.", "reply_count": 1},
	)
	got, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "C1"})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the agent reads", got, `The newest 4 messages in C1, the oldest of them first.

[1766912400.000100] 2025-12-28 09:00 UTC, Ana Torres (U1):
<@U0ADA> can you look, with <@U2|ben> (Ben) and <@U3>?
2 answers in its thread

[1766912460.000100] 2025-12-28 09:01 UTC, Ben (U2)
Files: log.txt, F1

[1766912520.000100] 2025-12-28 09:02 UTC, Deploys (B9):
Rolled back for <@U4> (Cleo).

[1766912580.000100] 2025-12-28 09:03 UTC, you:
I am on it.
1 answer in its thread`)
	same(t, "asked for", vendor.sent["conversations.history"], url.Values{"channel": {"C1"}, "limit": {"30"}})

	vendor.were()
	if _, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "C1", "before": at(500), "count": 900}); err != nil {
		t.Fatal(err)
	}
	same(t, "asked for", vendor.sent["conversations.history"], url.Values{"channel": {"C1"}, "limit": {"200"}, "latest": {at(500)}})
	for _, asked := range vendor.were() {
		if strings.HasSuffix(asked, "bots.info") {
			t.Error("a name was asked for that was known already")
		}
	}
}

func TestAChannelWithOlderMessagesSaysHowToReadThem(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	inAChannel(t, vendor)
	vendor.answers["conversations.history"] = asJSON(t, obj{"ok": true, "has_more": true, "messages": []obj{{"ts": at(1), "user": "U1", "text": "Hi"}}})
	got, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "C1", "count": 1})
	if err != nil || !strings.HasPrefix(got, "The newest 1 message in C1, the oldest of them first. For older ones, give before as "+at(1)+".\n") {
		t.Errorf("it reads %q (%v)", got, err)
	}
}

// Somebody may take another name, so none is kept for longer than the day.
func TestANameIsAskedForAgainTheNextDay(t *testing.T) {
	days, another := 0, program
	another.Tools = maps.Clone(program.Tools)
	another.Tools["read_channel"] = func(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
		q.Now = time.Date(2026, 3, 1+days, 12, 0, 0, 0, time.UTC)
		return readChannel(ctx, run, q)
	}
	vendor := newSlack(t)
	engine := companyOf(t, vendor, another)
	inAChannel(t, vendor, obj{"ts": at(0), "user": "U1", "text": "Hi"})
	for _, c := range []struct {
		day  int
		asks bool
	}{{0, true}, {0, false}, {1, true}} {
		days = c.day
		vendor.were()
		if _, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "C1"}); err != nil {
			t.Fatal(err)
		}
		if asks := slices.Contains(vendor.were(), "xoxb-ada users.info"); asks != c.asks {
			t.Errorf("on day %d the name was asked for: %v, want %v", c.day, asks, c.asks)
		}
	}
}

func TestWhatHasNoRoomIsTheOldest(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	var all []obj
	for i := range 40 {
		all = append(all, obj{"ts": at(i), "user": "U1", "text": strings.Repeat("ä", 1000)})
	}
	all = append(all, obj{"ts": at(40), "user": "U1", "text": strings.Repeat("ö", 9000)})
	inAChannel(t, vendor, all...)
	got, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "C1", "count": 200})
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(got)); n > 24_000 || !strings.HasSuffix(got, "ö… (1000 characters more)") {
		t.Errorf("it has %d characters and ends in %q", n, got[len(got)-60:])
	}
	first := all[41-strings.Count(got, "UTC, ")]["ts"].(string)
	if !strings.Contains(got, " For older ones, give before as "+first+".\n\n["+first+"]") {
		t.Errorf("it begins with %.200q", got)
	}
}

func TestAnAgentReadsWhatItWroteWithOnePerson(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	inAChannel(t, vendor, obj{"ts": at(0), "user": "U1", "text": "Hello"})
	vendor.answers["users.conversations"] = func(a ask) string {
		if a.form.Get("types") != "im" {
			t.Errorf("it lists %v", a.form)
		}
		return `{"ok":true,"channels":[{"id":"D2","user":"U2"},{"id":"D1","user":"U1"}]}`
	}
	if _, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "U1"}); err != nil {
		t.Fatal(err)
	}
	same(t, "read", vendor.sent["conversations.history"].Get("channel"), "D1")
	got, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "U9"})
	same(t, "with a stranger", []any{got, err}, []any{"You and U9 have not written to each other alone.", nil})
}

func TestAnEmptyChannelAndOneThatIsClosed(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	inAChannel(t, vendor)
	got, err := engine.Tool("ada", "read_channel", map[string]any{"channel": "C1", "before": at(0)})
	same(t, "an empty one", []any{got, err}, []any{"Nobody has written in C1 before " + at(0) + ".", nil})
	vendor.answers["conversations.history"] = isNo("channel_not_found")
	_, err = engine.Tool("ada", "read_channel", map[string]any{"channel": "C1"})
	refused(t, err, "Slack does not show the channel C1: there is no such channel, or it is a private one that you are not in.", "")
}

func TestAnAgentReadsAThread(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	inAChannel(t, vendor)
	vendor.answers["conversations.replies"] = aThread(t, some500(5))
	read := func(count int) string {
		got, err := engine.Tool("ada", "read_thread", map[string]any{"channel": "C1", "thread": at(0), "count": count})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := read(2)
	if !strings.HasPrefix(got, "The thread "+at(0)+" in C1: its first message and the newest 2 answers, with 3 left out between them.\n\n["+at(0)+"]") ||
		!strings.Contains(got, "answer 4") || !strings.HasSuffix(got, "answer 5") || strings.Contains(got, "answer 3") {
		t.Errorf("the agent reads %q", got)
	}
	if got = read(50); !strings.HasPrefix(got, "The thread "+at(0)+" in C1: its first message and 5 answers.\n\n") || strings.Count(got, "answer ") != 5 {
		t.Errorf("of all of it the agent reads %q", got)
	}
}

func TestAnAgentFindsChannels(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["conversations.list"] = func(a ask) string {
		if a.form.Get("types") != "public_channel,private_channel,mpim" || a.form.Get("exclude_archived") != "true" {
			t.Errorf("it lists %v", a.form)
		}
		if a.form.Get("cursor") == "" {
			return `{"ok":true,"channels":[{"id":"C1","name":"ops-de"},{"id":"C2","name":"general","topic":{"value":"All of us,\nand Ops"},"is_member":true}],"response_metadata":{"next_cursor":"2"}}`
		}
		return `{"ok":true,"channels":[{"id":"C3","name":"ops","is_private":true,"purpose":{"value":"What runs"}},{"id":"C4","name":"design"}]}`
	}
	got, err := engine.Tool("ada", "find_channels", map[string]any{"words": "#OPS"})
	same(t, "found", []any{got, err}, []any{`C2 #general (public): All of us, and Ops
C3 #ops (private, and you are not in it): What runs
C1 #ops-de (public, and you are not in it)`, nil})
	got, err = engine.Tool("ada", "find_channels", map[string]any{"words": "sales"})
	same(t, "nothing", []any{got, err}, []any{"No channel that you can see has sales in its name or its topic.", nil})

	vendor.answers["users.conversations"] = `{"ok":true,"channels":[{"id":"C2","name":"general"},{"id":"G1","name":"mpdm-ada--bo-1","is_mpim":true,"is_private":true}]}`
	got, err = engine.Tool("ada", "find_channels", nil)
	same(t, "its own", []any{got, err}, []any{"C2 #general (public)\nG1 #mpdm-ada--bo-1 (a direct message among several)", nil})
	vendor.answers["users.conversations"] = `{"ok":true,"channels":[]}`
	got, err = engine.Tool("ada", "find_channels", nil)
	same(t, "in none", []any{got, err}, []any{"You are in no channel yet. Somebody has to invite you.", nil})

	// A listing that never ends is not read for ever, and says that it is not all.
	vendor.answers["conversations.list"] = `{"ok":true,"channels":[{"id":"C1","name":"ops"}],"response_metadata":{"next_cursor":"more"}}`
	got, err = engine.Tool("ada", "find_channels", map[string]any{"words": "sales"})
	if err != nil || !strings.HasSuffix(got, "The workspace has more than could be read, so this may not be all.") {
		t.Errorf("the agent reads %q (%v)", got, err)
	}
}

func TestAnAgentFindsPeople(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["users.list"] = `{"ok":true,"members":[
		{"id":"U1","name":"atorres","profile":{"display_name":"Ana","real_name":"Ana Torres","title":"Head of\nOps"}},
		{"id":"U4","name":"ana.old","deleted":true,"profile":{"real_name":"Ana Old"}},
		{"id":"U5","name":"banana","is_bot":true,"profile":{"real_name":"Banana"}},
		{"id":"U2","name":"ben","profile":{"real_name":"Ben"}}]}`
	vendor.answers["usergroups.list"] = `{"ok":true,"usergroups":[{"id":"S1","name":"Analysts","handle":"analysts"},{"id":"S2","name":"Ops","handle":"ops"}]}`
	got, err := engine.Tool("ada", "find_people", map[string]any{"name": "@ana"})
	const people = "<@U1> Ana (Ana Torres), Head of Ops\n<@U5> Banana, an app"
	same(t, "found", []any{got, err}, []any{people + "\n<!subteam^S1> Analysts (@analysts), a user group", nil})
	// Slack's free plan has no user groups.
	vendor.answers["usergroups.list"] = isNo("paid_teams_only")
	got, err = engine.Tool("ada", "find_people", map[string]any{"name": "ana"})
	same(t, "without groups", []any{got, err}, []any{people, nil})

	var many []obj
	for i := range mostFound + 7 {
		many = append(many, obj{"id": "U" + strconv.Itoa(i), "name": fmt.Sprintf("ana%03d", i)})
	}
	vendor.answers["users.list"] = asJSON(t, obj{"ok": true, "members": many})
	got, err = engine.Tool("ada", "find_people", map[string]any{"name": "ana"})
	if err != nil || strings.Count(got, "<@U") != mostFound || !strings.HasSuffix(got, "\nThere are 7 more. Look for a longer part of the name.") {
		t.Errorf("of many the agent reads %q (%v)", got, err)
	}
}

const fileAt = "https://files.slack.com/files-pri/T1-F1/download/log.txt"

func aFile(t *testing.T, vendor *slack, is obj, kind, text string) {
	f := obj{"id": "F1", "name": "log.txt", "mimetype": "text/plain", "size": len(text), "url_private_download": fileAt}
	for name, value := range is {
		f[name] = value
	}
	vendor.answers["files.info"] = asJSON(t, obj{"ok": true, "file": f})
	vendor.answers[fileAt] = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", kind)
		_, _ = w.Write([]byte(text))
	})
}

func TestAnAgentReadsAFileThatIsText(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	aFile(t, vendor, nil, "text/plain", "one\ntwo\nthree\n")
	read := func(args map[string]any) string {
		args["file"] = "F1"
		got, err := engine.Tool("ada", "read_file", args)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	same(t, "all of it", read(map[string]any{}), "log.txt, F1, lines 1 to 3 of 3:\n\none\ntwo\nthree\n")
	same(t, "asked", vendor.were(), []string{"xoxb-ada files.info", "xoxb-ada " + fileAt})
	same(t, "a part of it", read(map[string]any{"from": 3}), "log.txt, F1, lines 3 to 3 of 3:\n\nthree\n")
	same(t, "past its end", read(map[string]any{"from": 4}), "log.txt, F1 has 3 lines, and none from 4 on.")

	aFile(t, vendor, nil, "text/plain", strings.Repeat(strings.Repeat("ä", 9999)+"\n", 5))
	same(t, "of a long one", read(map[string]any{}), "log.txt, F1, lines 1 to 2 of 5. For the rest, give from as 3:\n\n"+strings.Repeat(strings.Repeat("ä", 9999)+"\n", 2))
	aFile(t, vendor, nil, "text/plain", strings.Repeat("ä", 30_000)+"\nend")
	if got := read(map[string]any{}); len([]rune(got)) > 24_000 || !strings.HasPrefix(got, "log.txt, F1, lines 1 to 1 of 2. For the rest, give from as 2:\n\nää") || !strings.HasSuffix(got, "ä…") {
		t.Errorf("of one long line: %.120q", got)
	}
}

func TestAFileThatCannotBeRead(t *testing.T) {
	for name, c := range map[string]struct {
		is         obj
		kind, text string
		said       string
	}{
		"a picture":                {obj{"mimetype": "image/png"}, "image/png", "\x89PNG\x00\xff", "log.txt, F1 is no text (image/png), and only text can be read here."},
		"a picture without a zero": {obj{"mimetype": "image/gif"}, "image/gif", "GIF89a\xff\xfe", "log.txt, F1 is no text (image/gif), and only text can be read here."},
		"text with a zero in it":   {nil, "text/plain", "a\x00b", "log.txt, F1 is no text (text/plain), and only text can be read here."},
		// What Slack answers a token with that may not have the file.
		"the page to sign in on": {obj{"mimetype": "application/json"}, "text/html; charset=utf-8", "<html>", "Slack does not hand over log.txt, F1 (200 OK)."},
		"too big":                {obj{"size": 9 << 20}, "text/plain", "", "log.txt, F1 has 9 MB, and the most that is read here is 4 MB."},
		"somewhere else":         {obj{"is_external": true, "url_private": "https://docs.example.com/1"}, "", "", "log.txt, F1 is not at Slack, which has only a link to it: https://docs.example.com/1."},
		"nowhere":                {obj{"url_private_download": ""}, "", "", "Slack does not say where log.txt, F1 is."},
	} {
		t.Run(name, func(t *testing.T) {
			vendor := newSlack(t)
			engine := company(t, vendor)
			aFile(t, vendor, c.is, c.kind, c.text)
			_, err := engine.Tool("ada", "read_file", map[string]any{"file": "F1"})
			refused(t, err, c.said, "")
		})
	}
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["files.info"] = isNo("file_not_found")
	_, err := engine.Tool("ada", "read_file", map[string]any{"file": "F1"})
	refused(t, err, "Slack does not show the file F1: there is no such file, or it is in no channel that you are in.", "")
}
