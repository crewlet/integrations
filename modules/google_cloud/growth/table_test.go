package growth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// shop is a table with one method of each kind.
var shop = Catalog{
	At: "Shop", Levels: []string{"read", "operate", "administer"},
	Needs: map[Class]string{Read: "read", Operate: "operate", Admin: "administer"},
	Operations: func() []Operation {
		const at = "https://shop.googleapis.com/v1/"
		return []Operation{
			{ID: "shop.items.get", Method: "GET", URL: at + "{account}/items/{item}", As: "read"},
			{ID: "shop.items.create", Method: "POST", URL: at + "{account}/items", Class: Operate, As: "manage"},
			{ID: "shop.items.patch", Method: "PATCH", URL: at + "{account}/items/{item}", Class: Operate, As: "manage",
				Fields: []Field{{Path: "name", Class: Operate}, {Path: "itsPrice", Class: Admin}}},
			{ID: "shop.items.hide", Method: "POST", URL: at + "{account}/items/{item}:hide", Class: Operate, As: "manage"},
			{ID: "shop.items.batchHide", Method: "POST", URL: at + "{account}/items:batchHide", Class: Operate, As: "manage"},
			{ID: "shop.deals.mutate", Method: "POST", URL: at + "{account}/deals:mutate", Class: Operate, Most: Admin, As: "manage"},
			{ID: "shop.users.create", Method: "POST", URL: at + "{account}/users", Class: Admin, As: "manage"},
			{ID: "shop.accounts.close", Method: "POST", URL: at + "{account}:close", Class: Never, Why: "it ends the company's shop."},
		}
	},
}

// WHAT AN AGENT GIVES IS LOOKED AT BEFORE ANYTHING IS SENT: which tool it called, at which level,
// and each piece of the address, or an ID of dots and slashes would lead to somewhere else.
func TestACallIsHeldToItsMethod(t *testing.T) {
	item := []string{"account=a-1", "item=i-1"}
	for name, one := range map[string]struct {
		tool, level string
		asked       Asked
		says        string
	}{
		"no such method":              {"read", "read", Asked{Operation: "shop.items.list"}, `There is no method "shop.items.list"`},
		"one that is not offered":     {"administer", "administer", Asked{Operation: "shop.accounts.close"}, "is not offered: it ends the company's shop."},
		"a reading one by change":     {"change", "administer", Asked{Operation: "shop.items.get", Path: item}, "Call it with the tool read"},
		"a reading one by administer": {"administer", "administer", Asked{Operation: "shop.items.get", Path: item}, "Call it with the tool read"},
		"a changing one by read":      {"read", "administer", Asked{Operation: "shop.items.patch", Path: item}, "Call it with the tool change"},
		"a harmless one by the wrong": {"administer", "administer", Asked{Operation: "shop.items.hide", Path: item}, "Call it with the tool change"},
		"an administrator's":          {"change", "administer", Asked{Operation: "shop.users.create", Path: []string{"account=a-1"}}, "Call it with the tool administer"},
		"one that is judged by read":  {"read", "administer", Asked{Operation: "shop.deals.mutate", Path: item[:1]}, "Call it with the tool change"},
		"a level too low":             {"change", "read", Asked{Operation: "shop.items.patch", Path: item}, "needs the level operate, and you have read"},
		"a piece left out":            {"read", "read", Asked{Operation: "shop.items.get", Path: item[:1]}, `stands for {item}`},
		"a step up":                   {"read", "read", Asked{Operation: "shop.items.get", Path: []string{"account=a-1", "item=.."}}, `".." is none`},
		"a step in the same place":    {"read", "read", Asked{Operation: "shop.items.get", Path: []string{"account=.", "item=i-1"}}, `"." is none`},
		"more than one piece":         {"read", "read", Asked{Operation: "shop.items.get", Path: []string{"account=a-1", "item=i-1/secrets"}}, `"i-1/secrets" is none`},
		"a piece that it has not":     {"read", "read", Asked{Operation: "shop.items.get", Path: append([]string{"user=u-1"}, item...)}, "has no {user} in its address"},
		"no name":                     {"read", "read", Asked{Operation: "shop.items.get", Path: []string{"a-1"}}, "stands each as name=value"},
		"a body that nothing takes":   {"read", "read", Asked{Operation: "shop.items.get", Path: item, Body: `{"a": 1}`}, "takes no body"},
		"a body that is a list":       {"change", "operate", Asked{Operation: "shop.items.patch", Path: item, Body: `[]`}, "one JSON object"},
		"two bodies":                  {"change", "operate", Asked{Operation: "shop.items.patch", Path: item, Body: `{} {}`}, "nothing behind it"},
		"a field in both spellings":   {"change", "operate", Asked{Operation: "shop.items.patch", Path: item, Body: `{"itsPrice": 1, "its_price": 2}`}, "one field twice, as itsPrice and as its_price"},
		"one further in": {"change", "operate", Asked{Operation: "shop.items.patch", Path: item, Body: `{"sizes": [{"of": {"inStock": 1, "in_stock": 2}}]}`},
			"one field twice, as sizes[0].of.inStock and as in_stock"},
		"a parameter in both": {"change", "operate", Asked{Operation: "shop.items.patch", Path: item, Query: []string{"updateMask=name", "update_mask=itsPrice"}},
			"The query has updateMask twice, as update_mask too"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := shop.Call(one.asked, one.tool, one.level)
			says(t, err, one.says)
		})
	}
}

func patch(t *testing.T, mask, body string, was map[string]any) *Call {
	t.Helper()
	q := Asked{Operation: "shop.items.patch", Path: []string{"account=a-1", "item=i-1"}, Body: body}
	if mask != "" {
		q.Query = []string{mask}
	}
	call, err := shop.Call(q, "change", "administer")
	if err != nil {
		t.Fatal(err)
	}
	call.Was = was
	return call
}

// WHAT A CALL CHANGES IS WHAT GOOGLE CHANGES BY IT, in either spelling: what its mask names, and
// not what else stands in its body. A mask that is a * takes away what the body leaves out.
func TestWhatACallChanges(t *testing.T) {
	was := map[string]any{"name": "Old", "itsPrice": "5", "note": "x"}
	for name, one := range map[string]struct{ mask, body, want string }{
		"what the mask names":     {"updateMask=name", `{"name": "New", "itsPrice": "9"}`, `[{name Old New}]`},
		"the mask as snake_case":  {"update_mask=name", `{"name": "New", "itsPrice": "9"}`, `[{name Old New}]`},
		"the field as snake_case": {"updateMask=its_price", `{"itsPrice": "9"}`, `[{its_price 5 9}]`},
		"what the body leaves":    {"updateMask=note", `{"name": "New"}`, `[{note x <nil>}]`},
		"all of it":               {"updateMask=*", `{"name": "New"}`, `[{itsPrice 5 <nil>} {name Old New} {note x <nil>}]`},
		"no mask":                 {"", `{"name": "New"}`, `[{name Old New}]`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := fmt.Sprint(patch(t, one.mask, one.body, was).Changes()); got != one.want {
				t.Errorf("it changes %s, want %s", got, one.want)
			}
		})
	}
}

// One field that an administrator has to allow makes the whole call one, wherever it stands.
func TestTheHighestOfItsFieldsCounts(t *testing.T) {
	for mask, want := range map[string]Class{"name": Operate, "itsPrice": Admin, "itsPrice,name": Admin, "name,itsPrice": Admin, "name,note": Admin} {
		if got := patch(t, "updateMask="+mask, `{}`, nil).Class(); got != want {
			t.Errorf("a change of %s is of class %d, want %d", mask, got, want)
		}
	}
}

// AN ADMINISTRATOR ALLOWS WHAT THEY HAVE SEEN. Where anything that the plan rests on has moved
// since, it is another plan, and the engine asks again.
func TestAPlanIsHeldToWhatItRestsOn(t *testing.T) {
	judged := func(was map[string]any, beside any) any {
		t.Helper()
		plan, err := shop.Plan(context.Background(), "change", Act{Call: patch(t, "updateMask=name", `{"name": "New"}`, was), To: "rename", About: "i-1", Judged: beside})
		if err != nil {
			t.Fatal(err)
		}
		return plan.Judged
	}
	old := map[string]any{"name": "Old", "note": "x"}
	first := judged(old, nil)
	if first == "" || judged(map[string]any{"note": "x", "name": "Old"}, nil) != first {
		t.Error("the same thing is judged in two ways")
	}
	if judged(map[string]any{"name": "Old", "note": "y"}, nil) == first {
		t.Error("nobody sees that the thing has changed")
	}
	if judged(old, "its campaign") == first {
		t.Error("nobody sees that what is beside it has changed")
	}
}

// A PRODUCT MAY JUDGE A CALL BY WHAT IT DOES, up to the most that its method can. Both tools take
// it then, and what takes an administrator's word is not made by the one that asks for less.
func TestAProductJudgesItsOwnCalls(t *testing.T) {
	plan := func(tool string, a Act) (module.PlanAnswer, error) {
		t.Helper()
		call, err := shop.Call(Asked{Operation: "shop.deals.mutate", Path: []string{"account=a-1"}, Body: `{"price": 1}`}, tool, "administer")
		if err != nil {
			t.Fatal(err)
		}
		a.Call, a.To, a.About, a.Account.ID = call, "change a deal", "Deal", "a-1"
		a.Call.Header = http.Header{"Through": {"m-1"}}
		return shop.Plan(context.Background(), tool, a)
	}
	is, err := plan("change", Act{})
	if err != nil || is.Class != module.ClassOperate || is.Final || is.Money != nil || is.Writes[0].Request.Header.Get("Through") != "m-1" {
		t.Errorf("one that nobody judged is planned as %+v, %v", is, err)
	}
	money := &module.Money{Currency: "EUR", Adds: 5, Serves: true}
	if is, err = plan("change", Act{Class: Spend, Money: money, Final: true}); err != nil || is.Class != module.ClassSpend || is.Money != money || !is.Final {
		t.Errorf("one that spends is planned as %+v, %v", is, err)
	}
	_, err = plan("change", Act{Class: Spend})
	says(t, err, "its plan does not say what")
	_, err = plan("change", Act{Class: Admin})
	says(t, err, "Call it with the tool administer")
	each := []module.PlanChange{{About: "One"}, {About: "Two"}}
	if is, err = plan("administer", Act{Class: Admin, Changes: each}); err != nil || is.Class != module.ClassAdmin || len(is.Changes) != 2 || is.Changes[1].About != "Two" {
		t.Errorf("one that changes two things is planned as %+v, %v", is, err)
	}
}

// AN ADMINISTRATOR HAS ROOM FOR SO MANY FIELDS, and two never have one name.
func TestTheFieldsOfAChange(t *testing.T) {
	var all []Change
	for i := range mostFields + 2 {
		all = append(all, Change{Path: fmt.Sprintf("sizes.s%d", i), Now: i})
	}
	all[1].Path, all[2].Path = "sizes.S0", "?"
	fields, more := Fields(all)
	if len(fields) != mostFields || more != 2 || fields[0].Name != "sizes_s0" || fields[1].Name == fields[0].Name || fields[2].Name != "field_3" || fields[3].Label != "sizes.s3" || fields[3].After != "3" {
		t.Errorf("there are %d and %d more: %+v", len(fields), more, fields[:4])
	}
}

func TestWhereTheChangedThingIsRead(t *testing.T) {
	const at = "https://shop.googleapis.com/v1/a-1/items"
	for id, want := range map[string]string{
		"shop.items.patch": at + "/i:1", "shop.items.hide": at + "/i:1", "shop.items.create": "", "shop.items.batchHide": "",
	} {
		path := map[string]string{"account": "a-1"}
		if op, _ := shop.Find(id); strings.Contains(op.URL, "{item}") {
			path["item"] = "i:1"
		}
		call, err := shop.New(id, path, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := call.Resource(); got != want {
			t.Errorf("%s changes %q, want %q", id, got, want)
		}
	}
}

// An agent reads whether it may try again, or has to ask a person.
func TestWhatAnAgentReadsOfAFault(t *testing.T) {
	for name, one := range map[string]struct {
		fault        Fault
		says, remedy string
	}{
		"an outage":     {Fault{Status: 503, Outcome: module.OutcomeDown, Said: "internal"}, "Shop did not answer (503). Try again in a few minutes.", ""},
		"too many":      {Fault{Status: 429, Outcome: module.OutcomeBusy, Said: "Quota exceeded"}, "Shop asks for fewer calls. Try again later: Quota exceeded", ""},
		"no sign-in":    {Fault{Status: 401, Outcome: module.OutcomeRefused}, "Google does not let Crewlet sign in as this agent.", "Agents tab"},
		"no right":      {Fault{Status: 403, Outcome: module.OutcomeForbidden, Said: "no"}, "Shop does not let this agent do that: no", "Agents tab"},
		"a wrong field": {Fault{Status: 400, Outcome: module.OutcomeWrong}, "Shop refused this: 400", ""},
	} {
		refused, is := errors.AsType[*module.Refused](Told(&one.fault, "Shop"))
		if !is || refused.Said != one.says || !strings.Contains(refused.Remedy, one.remedy) || (refused.Remedy == "") != (one.remedy == "") {
			t.Errorf("%s: an agent reads %+v", name, refused)
		}
	}
}

// A NO IS ABOUT WHOEVER MADE THE CALL, and so is what to do about it. An outage is about nobody.
func TestAFaultIsToldByWhoeverMadeTheCall(t *testing.T) {
	var q module.Question
	q.Base = module.Values{"identity_project": "acme-identity"}
	const reader = "crewlet-reader@acme-identity.iam.gserviceaccount.com"
	who := map[string]func(error) error{
		"an agent":              func(err error) error { return Told(err, "Shop") },
		"the company's sign-in": func(err error) error { return ToldSignedIn(err, "Shop", "an owner") },
		"the reader": func(err error) error {
			return ToldReader(err, "Shop", q, module.Waits{For: "Invite it", URL: "https://shop.example.com/users"})
		},
		"anyone":                     func(err error) error { return ToldAnyone(err, "Shop") },
		"an agent's row on the page": func(err error) error { return Identity{At: "Shop"}.reading(err) },
	}
	var (
		refused   = Fault{Status: 401, Outcome: module.OutcomeRefused, Said: "Token has been revoked."}
		forbidden = Fault{Status: 403, Outcome: module.OutcomeForbidden, Said: "No permission."}
		off       = Fault{Status: 403, Outcome: module.OutcomeForbidden, Said: "The API is disabled.", Reasons: []string{"PERMISSION_DENIED", "SERVICE_DISABLED"}}
		offOlder  = Fault{Status: 403, Outcome: module.OutcomeForbidden, Said: "The API is disabled.", Reasons: []string{"accessNotConfigured"}}
		busy      = Fault{Status: 429, Outcome: module.OutcomeBusy, Said: "Quota exceeded."}
		down      = Fault{Status: 503, Outcome: module.OutcomeDown}
		wrong     = Fault{Status: 400, Outcome: module.OutcomeWrong, Said: "No such field."}
	)
	const row, turnsOn = "Look at what this agent's row on the Agents tab asks for", "Save the connection's form, which turns it on, and wait a few minutes"
	for _, one := range []struct {
		who               string
		fault             Fault
		says, remedy, url string
	}{
		{"an agent", refused, "Google does not let Crewlet sign in as this agent: Token has been revoked.", row, ""},
		{"an agent", forbidden, "Shop does not let this agent do that: No permission.", row + ". Some methods need a higher role, which the tool operations names", ""},
		{"the company's sign-in", refused, "Google does not take the company's sign-in: Token has been revoked.", "Sign in again on the connection's settings", ""},
		{"the company's sign-in", forbidden, "Shop does not let the person who signed in do that: No permission.", "Sign in as an owner on the connection's settings", ""},
		{"the reader", refused, "Google does not let Crewlet sign in as the company's reader, " + reader + ": Token has been revoked.",
			"Save the connection's form, which makes that account again where it is gone. If Google still says no, turn the account on where it is off, or run Google Cloud's setup script again",
			"https://console.cloud.google.com/iam-admin/serviceaccounts?project=acme-identity"},
		{"the reader", forbidden, "Shop does not let the company's reader, " + reader + ", do that: No permission.", "Invite it", "https://shop.example.com/users"},
		{"the reader", off, "The API of Shop is off in the identity project.", turnsOn, ""},
		{"the reader", offOlder, "The API of Shop is off in the identity project.", turnsOn, ""},
		{"an agent's row on the page", off, "The API of Shop is off in the identity project.", turnsOn, ""},
		{"anyone", refused, "Shop refused this: Token has been revoked.", "", ""},
	} {
		got, is := errors.AsType[*module.Refused](who[one.who](&one.fault))
		if want := (module.Refused{Said: one.says, Remedy: one.remedy, URL: one.url}); !is || *got != want {
			t.Errorf("%s, %d %v, reads\n%+v, want\n%+v", one.who, one.fault.Status, one.fault.Reasons, got, want)
		}
	}
	// The page keeps every other answer of Google's as it is.
	if err := who["an agent's row on the page"](&forbidden); !errors.Is(err, &forbidden) {
		t.Errorf("an agent's row on the page reads %v", err)
	}
	delete(who, "an agent's row on the page")
	for name, told := range who {
		for says, fault := range map[string]*Fault{
			"Shop asks for fewer calls. Try again later: Quota exceeded.": &busy,
			"Shop did not answer (503). Try again in a few minutes.":      &down,
			"Shop refused this: No such field.":                           &wrong,
		} {
			if got, is := errors.AsType[*module.Refused](told(fault)); !is || *got != (module.Refused{Said: says}) {
				t.Errorf("%s reads %+v, want %q", name, got, says)
			}
		}
		if other := errors.New("no route"); !errors.Is(told(other), other) {
			t.Errorf("%s does not read %v as it is", name, other)
		}
	}
}

// An agent that looks for a method reads what calling it will take.
func TestAMethodIsFound(t *testing.T) {
	find := func(args string) string {
		t.Helper()
		q := module.ToolQuestion{Args: json.RawMessage(args)}
		q.Agent.Level = "read"
		out, err := shop.Search(context.Background(), nil, q)
		if err != nil {
			t.Fatal(err)
		}
		return out.(string)
	}
	lines := strings.Split(strings.TrimSpace(find(`{"text": "Items"}`)), "\n")
	if len(lines) != 5 || !slices.ContainsFunc(lines, func(l string) bool {
		return l == "shop.items.patch | PATCH https://shop.googleapis.com/v1/{account}/items/{item} | change | at once, asks for itsPrice | role: any | needs the level operate"
	}) {
		t.Errorf("an agent finds\n%s", strings.Join(lines, "\n"))
	}
	for _, kind := range []string{"change", "administer"} {
		if got := find(`{"text": "deals", "kind": "` + kind + `"}`); !strings.Contains(got, "| change or administer | at once, or asks an administrator, by what it changes |") {
			t.Errorf("an agent that looks for %s reads %s", kind, got)
		}
	}
	if got := find(`{"text": "users", "kind": "change"}`); !strings.Contains(got, "No method has all of these words") {
		t.Errorf("another tool's method is found: %s", got)
	}
	if got := find(`{"text": "close"}`); !strings.Contains(got, "not offered: it ends the company's shop.") {
		t.Errorf("an agent does not read why: %s", got)
	}
}
