package moduletest_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// draft is a plan that opens a draft, writes to it and publishes it. Where it is staged, it says
// what throws the draft away too.
func draft(staged bool) module.PlanAnswer {
	id := module.Brought("draft.id")
	plan := module.PlanAnswer{Class: module.ClassPublic, To: "publish a notice", Staged: staged, Changes: []module.PlanChange{{About: "The notice", Text: "We moved."}},
		Writes: []module.PlanWrite{write("open a draft", "POST", "drafts", ""), write("write it", "PUT", "drafts/"+id, `{"draft":"`+id+`"}`), write("publish it", "POST", "drafts/"+id+"/publish", "")}}
	plan.Writes[0].Name, plan.Writes[0].Answer = "draft", map[string]string{"id": "data.id", "title": "data.title"}
	if staged {
		undo := write("throw the draft away", "DELETE", "drafts/"+id, "")
		plan.Undo = &undo
	}
	return plan
}

// AN ID IS READ BY ITS NAME UNTIL THE VENDOR SAYS IT, and then stands wherever it was named. ONLY
// AN ID GOES THERE: where the answer has none, nothing more is sent.
func TestAWriteThatNeedsAnID(t *testing.T) {
	engine := opens(t, always(draft(true)), nobody)
	plan, err := engine.Plan("ada", "publish", nil)
	if err != nil {
		t.Fatal(err)
	}
	second := plan.Writes[1].Request
	if body, _ := io.ReadAll(second.Body); plan.Writes[0].Name != "draft" || second.URL.Path != "/v1/drafts/{draft.id}" || string(body) != `{"draft":"{draft.id}"}` ||
		plan.Undo == nil || plan.Undo.Request.Method != "DELETE" || plan.Undo.Request.URL.Path != "/v1/drafts/{draft.id}" {
		t.Errorf("the second is %s with %s, and the undo %+v", second.URL, body, plan.Undo)
	}

	unsaid := func(has string) string {
		return "made, not_sent (the vendor made the one before it, and its answer doesn't say its id: at data.id it has " + has + "), not_sent (one before it was not made)"
	}
	for says, c := range map[string]struct{ id, want string }{
		`"a_1.b:c/d-e"`:                      {"a_1.b:c/d-e", ""},
		`123456789012345678`:                 {"123456789012345678", ""},
		`"` + strings.Repeat("a", 128) + `"`: {strings.Repeat("a", 128), ""},
		`"` + strings.Repeat("a", 129) + `"`: {"", unsaid(`"` + strings.Repeat("a", 129) + `"`)},
		`""`:                                 {"", unsaid(`""`)},
		`null`:                               {"", unsaid(`""`)},
		`{"of":"a"}`:                         {"", unsaid(`""`)},
		`"a b"`:                              {"", unsaid(`"a b"`)},
		`"a?b"`:                              {"", unsaid(`"a?b"`)},
		`"-a"`:                               {"", unsaid(`"-a"`)},
	} {
		var sent []string
		engine := opens(t, always(draft(false)), func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			sent = append(sent, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/v1/")+" "+string(body))
			fmt.Fprintf(w, `{"data":{"id":%s}}`, says)
		})
		told, err := engine.Allow("ada", "publish", nil)
		if err != nil {
			t.Errorf("%.40s: %v", says, err)
			continue
		}
		if c.want != "" {
			for i := range told {
				told[i].Answer = nil
			}
			if got := outcomes(told); got != c.want || len(sent) != 1 {
				t.Errorf("%.40s: the agent is told %s, after %q", says, got, sent)
			}
			continue
		}
		if want := []string{"POST drafts ", "PUT drafts/" + c.id + ` {"draft":"` + c.id + `"}`, "POST drafts/" + c.id + "/publish "}; !slices.Equal(sent, want) {
			t.Errorf("%.40s: sent are %q, want %q", says, sent, want)
		}
	}
}

// A STAGED PLAN THAT STOPS EARLY IS THROWN AWAY, and one whose last write may have been done is
// left alone.
func TestAStagedPlanThatStops(t *testing.T) {
	refuses := func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) }
	breaks := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
	const (
		opens3 = "POST drafts, PUT drafts/7, POST drafts/7/publish"
		no     = "refused (the vendor answered 403 (forbidden))"
		broke  = "unknown (the vendor broke off before its answer)"
		unsent = "not_sent (one before it was not made)"
	)
	for name, c := range map[string]struct {
		at         string // which request the vendor fails, and how
		how        func(http.ResponseWriter)
		sent, told string
	}{
		"it is done":               {"", nil, opens3, "made 7, made, made"},
		"no draft":                 {"POST drafts", refuses, "POST drafts", no + ", " + unsent + ", " + unsent},
		"nobody knows its id":      {"POST drafts", breaks, "POST drafts", broke + ", " + unsent + ", " + unsent},
		"it can't be written":      {"PUT drafts/7", refuses, "POST drafts, PUT drafts/7, DELETE drafts/7", "made 7, " + no + ", " + unsent + ", made"},
		"no word of what is in it": {"PUT drafts/7", breaks, "POST drafts, PUT drafts/7, DELETE drafts/7", "made 7, " + broke + ", " + unsent + ", made"},
		"it is not published":      {"POST drafts/7/publish", refuses, opens3 + ", DELETE drafts/7", "made 7, made, " + no + ", made"},
		"no word of the last":      {"POST drafts/7/publish", breaks, opens3, "made 7, made, " + broke},
	} {
		t.Run(name, func(t *testing.T) {
			var sent []string
			engine := opens(t, always(draft(true)), func(w http.ResponseWriter, r *http.Request) {
				one := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/v1/")
				if sent = append(sent, one); one == c.at {
					c.how(w)
					return
				}
				fmt.Fprint(w, `{"data":{"id":7}}`)
			})
			told, err := engine.Allow("ada", "publish", nil)
			if got := outcomes(told); err != nil || got != c.told || strings.Join(sent, ", ") != c.sent {
				t.Errorf("the agent is told\n  %s, %v\nwant\n  %s\nafter\n  %q\nwant\n  %s", got, err, c.told, sent, c.sent)
			}
		})
	}
}

// NOTHING IS THROWN AWAY WHERE NOTHING WAS BEGUN, also where the undo needs no id: it could only
// hit what somebody else began.
func TestAnUndoWhereNothingWasBegun(t *testing.T) {
	plan, sent := draft(true), 0
	undo := write("throw away what is open", "DELETE", "drafts/open", "")
	plan.Undo = &undo
	engine := opens(t, always(plan), func(w http.ResponseWriter, _ *http.Request) {
		sent++
		w.WriteHeader(http.StatusForbidden)
	})
	if told, err := engine.Allow("ada", "publish", nil); err != nil || sent != 1 || len(told) != 3 {
		t.Errorf("%d requests were sent, and the agent is told %s, %v", sent, outcomes(told), err)
	}
}

// WRITES THAT DON'T HANG TOGETHER are refused as the program's author tries them.
func TestAPlanThatDoesNotHangTogether(t *testing.T) {
	needs := func(at, of, there string) string {
		return at + ` needs "` + of + `", and no write before it brings that: it is the name of a write and one under its answer, as edit.id (there is ` + there + ")"
	}
	const (
		together = "staged says that the writes take effect with the last of them: it goes with two or more, and without each"
		bare     = "undo has no name, no answer and no file"
		both     = "draft.id, draft.title"
	)
	at := func(url string) module.PlanWrite {
		w := write("publish it", "POST", "", "")
		w.Request.URL.Path = url
		return w
	}
	for name, c := range map[string]struct {
		change func(*module.PlanAnswer)
		want   string
	}{
		"it is fine": {func(*module.PlanAnswer) {}, ""},
		"nobody has that name": {func(p *module.PlanAnswer) { p.Writes[2] = at("/v1/" + module.Brought("edit.id")) },
			needs("writes[2]", "edit.id", both)},
		"it needs its own": {func(p *module.PlanAnswer) {
			w := at("/v1/" + module.Brought("draft.id"))
			w.Name, w.Answer = p.Writes[0].Name, p.Writes[0].Answer
			p.Writes[0] = w
		}, needs("writes[0]", "draft.id", "none")},
		"two have one name": {func(p *module.PlanAnswer) { p.Writes[1].Name = "draft" }, `writes[1].name is "draft", as that of a write before it`},
		"a name of words": {func(p *module.PlanAnswer) { p.Writes[1].Name = "The text" },
			`writes[1].name is "The text", and a name is small letters and digits with single underscores between them, a letter first, and at most 40 characters`},
		"each by itself": {func(p *module.PlanAnswer) { p.Staged, p.Undo, p.Each, p.Writes = false, nil, true, p.Writes[:2] },
			`writes[1] needs "draft.id", and each says that every write stands by itself` + "\n" + `writes[1] needs "draft.id", and each says that every write stands by itself`},
		"staged, and one alone": {func(p *module.PlanAnswer) { p.Writes = p.Writes[:1] }, together},
		"staged, and each by itself": {func(p *module.PlanAnswer) {
			p.Each, p.Undo, p.Writes = true, nil, []module.PlanWrite{p.Writes[0], write("write it", "PUT", "drafts/1", "")}
		}, together},
		"an undo of what has its effect": {func(p *module.PlanAnswer) { p.Staged = false }, "undo throws away what has no effect yet: it goes with staged"},
		"an undo with a name":            {func(p *module.PlanAnswer) { p.Undo.Name = "gone" }, bare},
		"an undo with an answer":         {func(p *module.PlanAnswer) { p.Undo.Answer = map[string]string{"id": "id"} }, bare},
		"an undo without a word":         {func(p *module.PlanAnswer) { p.Undo.To = "" }, "undo.to is empty, and says what is done"},
		"an undo of something else": {func(p *module.PlanAnswer) {
			u := write("throw it away", "DELETE", module.Brought("edit.id"), "")
			p.Undo = &u
		},
			needs("undo", "edit.id", both)},
	} {
		t.Run(name, func(t *testing.T) {
			plan := draft(true)
			c.change(&plan)
			_, err := opens(t, always(plan), nobody).Plan("ada", "publish", nil)
			if c.want == "" && err != nil || c.want != "" && (err == nil || err.Error() != "the engine does not take the plan: "+c.want) {
				t.Errorf("it says\n  %v\nwant\n  the engine does not take the plan: %s", err, c.want)
			}
		})
	}

	// What the library has no way to write.
	const plan = `{"answer":{"class":"operate","to":"tag it","writes":[{"name":"tag","to":"make it","method":"POST","url":"` + api + `tags","as":"key","answer":{"id":"id"}},` +
		`{"to":"hang it","method":"POST","url":%s,"as":"key"}]}}`
	for url, want := range map[string]string{
		`["` + api + `tags/",{"from":"tag.id"}]`:               "",
		`["https://",{"from":"tag.id"},"/v1"]`:                 `the engine does not take the plan: writes[1]: its address has "tag.id" before its path, where only the host is`,
		`["https://api.",{"from":"tag.id"},".example.com/v1"]`: `the engine does not take the plan: writes[1]: its address has "tag.id" before its path, where only the host is`,
		`[{"file":"args.picture"}]`:                            "an address is a text, or a list of texts and of from",
	} {
		_, err := opens(t, script(fmt.Sprintf(plan, url)), nobody).Plan("ada", "publish", nil)
		if (err == nil) != (want == "") || err != nil && !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%s: it says %v, want %q", url, err, want)
		}
	}

	// A REQUEST OF THE PROGRAM'S OWN is refused it too, in any language.
	var reads string
	own := program(func(_ context.Context, in io.Reader, out io.Writer) error {
		from := bufio.NewReader(in)
		if _, err := from.ReadString('\n'); err != nil {
			return err
		}
		fmt.Fprintln(out, `{"call":1,"send":{"method":"POST","url":"`+api+`search","as":"key","body":[{"from":"tag.id"}]}}`)
		reads, _ = from.ReadString('\n')
		fmt.Fprintln(out, `{"answer":{"refused":{"said":"No."}}}`)
		return nil
	})
	if _, err := opens(t, own, nobody).Plan("ada", "publish", nil); err == nil || !strings.Contains(reads, "stands in what a plan writes alone") {
		t.Errorf("a program that sends such a request reads %s, and plans with %v", reads, err)
	}
}
