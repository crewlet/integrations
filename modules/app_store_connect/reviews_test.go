package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// reviewed has 30 reviews of Field Notes, each as long as the text says, and the first with
// a reply.
func reviewedStore(t *testing.T, length int) *store {
	s := newStore(t)
	s.roles[adas] = apple.RoleCustomerSupport
	var all []ref
	for i := range 30 {
		id := fmt.Sprintf("r%02d", i)
		s.put("customerReviews", id, map[string]any{"rating": 2, "title": "Hm", "body": strings.Repeat("x", length), "reviewerNickname": "jo.of.kent", "territory": "GBR", "createdDate": "2026-12-01"}, map[string]any{"response": nil})
		all = append(all, ref{"customerReviews", id})
	}
	s.put("customerReviewResponses", "a1", map[string]any{"responseBody": "Sorry!", "state": "PUBLISHED"}, nil)
	s.things[all[0]].relations["response"] = ref{"customerReviewResponses", "a1"}
	s.things[ref{"apps", notes}] = thing{s.things[ref{"apps", notes}].attributes, map[string]any{"customerReviews": all}}
	s.things[ref{"apps", atlas}] = thing{s.things[ref{"apps", atlas}].attributes, map[string]any{"customerReviews": []ref{{"customerReviews", "m1"}}}}
	s.put("customerReviews", "m1", map[string]any{"rating": 5, "body": "Good maps"}, map[string]any{"response": nil})
	return s
}

func TestReviewsFitWhatAnAgentReads(t *testing.T) {
	engine := company(t, reviewedStore(t, 2_000), "read")
	engine.Agents["ada"].Level = "operate"
	seen := map[string]bool{}
	args := map[string]any{"app": notes}
	for range 30 {
		got, err := engine.Tool("ada", "reviews", args)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "jo.of.kent") {
			t.Fatal("the reviewer is named")
		}
		var page reviewPage
		if err := json.Unmarshal([]byte(got), &page); err != nil {
			t.Fatalf("a page is cut: %v", err)
		}
		for _, r := range page.Reviews {
			seen[r.ID] = true
			if r.ID == "r00" && (r.Reply != "Sorry!" || r.ReplyState != "PUBLISHED") {
				t.Errorf("the reply reads %+v", r)
			}
		}
		if page.NextCursor == "" {
			break
		}
		args["cursor"] = page.NextCursor
	}
	if len(seen) != 30 {
		t.Errorf("%d of 30 reviews are shown", len(seen))
	}
	_, err := engine.Tool("ada", "reviews", map[string]any{"app": atlas})
	refusal(t, err, "not one of yours")
}

func TestAReplyIsReadBesideItsReview(t *testing.T) {
	s := reviewedStore(t, 20)
	engine := company(t, s, "operate")
	replies := func(all ...string) map[string]any { return map[string]any{"app": notes, "replies": all} }
	plan, err := engine.Plan("ada", "reply_to_reviews", replies("r00: We mended it: see 2.1", "r01:Thank you"))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Class != module.ClassPublic || !plan.Each || len(plan.Changes) != 2 || plan.To != "reply to 2 reviews of Field Notes ("+notes+")" {
		t.Fatalf("the plan is %+v", plan)
	}
	first := plan.Changes[0]
	if first.Text != "We mended it: see 2.1" || first.Answers.Rating != 2 || first.Answers.Author != "jo.of.kent" || len(first.Fields) != 1 || first.Fields[0].Before != "Sorry!" {
		t.Errorf("the first reply is shown as %+v", first)
	}
	told, err := engine.Allow("ada", "reply_to_reviews", replies("r01:Thank you"))
	if err != nil || len(told) != 1 || told[0].Outcome != moduletest.Made || told[0].Answer["state"] != "PENDING_PUBLISH" {
		t.Errorf("it is told %+v: %v", told, err)
	}
	if len(s.writes) != 1 || !strings.Contains(s.writes[0], `"id":"r01"`) {
		t.Errorf("Apple was sent %q", s.writes)
	}
	for says, args := range map[string]map[string]any{
		"is no review of":   replies("m1: Thanks"),
		"two replies":       replies("r01:a", "r01:b"),
		"has 0 characters":  replies("r01: "),
		"1 to 5970":         replies("r01:" + strings.Repeat("é", 5971)),
		"a review's ID and": replies("Thank you all"),
		"1 to 10 of them":   replies(strings.Split(strings.Repeat("r01:a,", 10)+"r02:a", ",")...),
	} {
		_, err := engine.Plan("ada", "reply_to_reviews", args)
		refusal(t, err, says)
	}
}

func TestSalesAreAddedUpAndNeverAcrossCurrencies(t *testing.T) {
	s := newStore(t)
	s.roles[adas] = apple.RoleSales
	engine := company(t, s, "read")
	_, err := engine.Tool("ada", "sales", map[string]any{"date": "2026-01-31"})
	refusal(t, err, "no vendor number")
	engine.Given["vendor_number"] = "80012345"
	s.refuse["/v1/salesReports"] = "404 NOT_FOUND"
	if got, err := engine.Tool("ada", "sales", map[string]any{"date": "2026-01-31"}); err != nil || !strings.Contains(got, "no report of 2026-01-31") {
		t.Errorf("a day without a report reads %q: %v", got, err)
	}
	delete(s.refuse, "/v1/salesReports")
	const head = "Title\tApple Identifier\tParent Identifier\tCountry Code\tProduct Type Identifier\tUnits\tDeveloper Proceeds\tCurrency of Proceeds"
	s.files["/v1/salesReports"] = zipped(t, head,
		"Field Notes\t"+notes+"\t\tUS\t1F\t3\t0.7\tUSD", "Field Notes\t"+notes+"\t\tUS\t1F\t-1\t0.70\tUSD", "Field Notes\t"+notes+"\t\tUS\t1F\t1\t0.61\tEUR",
		"Pro\t999\tNOTES\tUS\tIAY\t2\t1.25\tUSD", "Field Maps\t"+atlas+"\t\tUS\t1F\t9\t9\tUSD", "Maps Pro\t998\tMAPS\tUS\tIAY\t9\t9\tUSD")
	got, err := engine.Tool("ada", "sales", map[string]any{"date": "2026-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	want := "Sales of 2026-01-31, Pacific time\napp\ttitle\tterritory\tkind of product\tunits\tproceeds\tcurrency\n" +
		notes + "\tField Notes\tUS\t1F\t1\t0.61\tEUR\n" + notes + "\tField Notes\tUS\t1F\t2\t1.4\tUSD\n" + notes + "\tPro\tUS\tIAY\t2\t2.5\tUSD\n"
	if got != want {
		t.Errorf("it reads\n%s\nand not\n%s", got, want)
	}
}

func TestMoneyKeepsItsFractions(t *testing.T) {
	for text, want := range map[string]string{"0.70": "0.7", "-1.250001": "-1.250001", "12": "12", "0": "0", "-0.05": "-0.05"} {
		if n, err := micros(text); err != nil || money(n) != want {
			t.Errorf("%s comes out as %s: %v", text, money(n), err)
		}
	}
	for _, text := range []string{"", "x", "1.2345678", "--1", "1.-2"} {
		if n, err := micros(text); err == nil {
			t.Errorf("%q is taken for %d", text, n)
		}
	}
}
