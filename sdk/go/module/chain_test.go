package module_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// AN ID THAT AN EARLIER WRITE BRINGS IS NAMED WHERE IT GOES, in an address, in a JSON text and in
// a form, and whatever stands around it goes to the engine as it is.
func TestARequestThatNeedsAnID(t *testing.T) {
	edit := module.Brought("edit.id")
	open := request(t.Context(), "POST", apps+"/edits", nil)
	upload := request(t.Context(), "PUT", apps+"/edits/"+edit+"/tracks/a%2Fb?of="+edit+"&x=1#top", strings.NewReader(`{"edit":"`+edit+`","n":[`+edit+"]}"))
	commit := request(t.Context(), "POST", apps+"/edits/"+edit+":commit", nil)
	drop := request(t.Context(), "DELETE", apps+"/edits/"+edit, nil)
	p := plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
		return module.PlanAnswer{Class: module.ClassOperate, To: "tag it", Staged: true, Writes: []module.PlanWrite{
			{Name: "edit", To: "open an edit", As: "key", Request: open, Answer: map[string]string{"id": "id"}},
			{To: "upload it", As: "key", Request: upload},
			{To: "commit it", As: "key", Request: commit},
		}, Undo: &module.PlanWrite{To: "throw it away", As: "key", Request: drop}}, nil
	})
	const from = `{"from":"edit.id"}`
	asks(t, p, planned).ends(`{"answer":{"class":"operate","to":"tag it","staged":true,` +
		`"writes":[{"name":"edit","to":"open an edit","method":"POST","url":"` + apps + `/edits","as":"key","answer":{"id":"id"}},` +
		`{"to":"upload it","method":"PUT","url":["` + apps + `/edits/",` + from + `,"/tracks/a%2Fb?of=",` + from + `,"&x=1"],"as":"key",` +
		`"body":["{\"edit\":\"",` + from + `,"\",\"n\":[",` + from + `,"]}"]},` +
		`{"to":"commit it","method":"POST","url":["` + apps + `/edits/",` + from + `,":commit"],"as":"key"}],` +
		`"undo":{"to":"throw it away","method":"DELETE","url":["` + apps + `/edits/",` + from + `],"as":"key"}}}`)
}

// AN ID HAS NO PLACE ELSEWHERE: a header is not among what the engine fills in, and a program
// reads the answers to its own requests itself.
func TestAnIDThatHasNoPlace(t *testing.T) {
	headed := request(t.Context(), "POST", apps, nil)
	headed.Header.Set("Referer", apps)
	headed.Header.Set("If-Match", module.Brought("edit.id"))
	asks(t, writes(module.PlanWrite{As: "key", Request: headed}), planned).ends(
		`{"failed":"write 1 of the plan: a Brought stands in the address and the body of a request alone, and this one has it in a header"}`)
	undo := plans(func(ctx context.Context, _ *module.Run, _ module.PlanQuestion) (module.PlanAnswer, error) {
		return module.PlanAnswer{Class: module.ClassOperate, To: "tag it", Writes: []module.PlanWrite{{As: "key", Request: request(ctx, "POST", apps, nil)}},
			Undo: &module.PlanWrite{As: "key"}}, nil
	})
	asks(t, undo, planned).ends(`{"failed":"the undo of the plan: it has no Request, or one without an address"}`)

	for name, req := range map[string]func(context.Context) *http.Request{
		"in its address": func(ctx context.Context) *http.Request {
			return request(ctx, "GET", apps+"/"+module.Brought("edit.id"), nil)
		},
		"in its body": func(ctx context.Context) *http.Request {
			return request(ctx, "POST", apps, strings.NewReader("a"+module.Brought("edit.id")))
		},
	} {
		p := plans(func(ctx context.Context, run *module.Run, _ module.PlanQuestion) (module.PlanAnswer, error) {
			resp, err := run.HTTP("key").Do(req(ctx))
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			if err == nil || !strings.HasSuffix(err.Error(), "a Brought stands in the writes of a plan alone: the program reads the answers to its own requests") {
				t.Errorf("one %s says %v", name, err)
			}
			return module.PlanAnswer{}, &module.Refused{Said: "No."}
		})
		asks(t, p, planned).ends(`{"answer":{"refused":{"said":"No."}}}`)
	}
}
