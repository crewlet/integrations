package admob

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

// change makes any change of the tool's kind.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	return planned(ctx, run, q, call, err)
}

// planned is the plan of a call in the agent's accounts.
func planned(ctx context.Context, run *module.Run, q module.PlanQuestion, call *growth.Call, err error) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	if call, err = made(q.Agent.Scope, call, err); err != nil {
		return none, err
	}
	if err = before(ctx, run, call); err != nil {
		return none, err
	}
	if call.Given, err = changes(call); err != nil {
		return none, err
	}
	at := call.Path["accountsId"]
	act := growth.Act{
		Call: call, To: says(call), About: at, Account: module.PlanAccount{ID: at, Name: at}, Target: call.Path["mediationGroupsId"],
		Answer: map[string]string{"name": "name"},
	}
	switch call.Op.ID {
	case createsApp:
		act.Answer["app_id"] = "appId"
	case createsUnit:
		act.Answer["ad_unit_id"] = "adUnitId"
	case mapsUnits:
		act.Answer = nil
	}
	if call.Was != nil {
		act.About = named(call.Was, act.Target)
	}
	plan, err := catalog.Plan(ctx, q.Tool, act)
	if err == nil && plan.Class == module.ClassAdmin {
		plan.Final = true
		plan.Notes = append(plan.Notes, why[call.Op.ID])
	}
	return plan, err
}

// why says what an administrator would not see from the change itself.
var why = map[string]string{
	createsApp:   "An app stays linked to its store, and AdMob's API deletes none.",
	changesGroup: "A line that is removed can't be enabled again. A new one can take its place.",
	stopsTest:    "The group then has the lines of the treatment, and those of its own that the treatment lacks are removed.",
}

// named is a thing in the words of a person: its name and its ID.
func named(of map[string]any, id string) string {
	name, _ := of["displayName"].(string)
	if name == "" {
		return id
	}
	return growth.Line(name, 120) + " (" + id + ")"
}

// says is what a call does, as the middle of the question that an administrator reads.
func says(call *growth.Call) string {
	name := func(of map[string]any) string {
		name, _ := of["displayName"].(string)
		return growth.Line(name, 80)
	}
	in := " in the mediation group " + name(call.Was)
	switch call.Op.ID {
	case createsApp:
		by, _ := call.Body["manualAppInfo"].(map[string]any)
		if growth.Lookup(call.Body, "linkedAppInfo.appStoreId") != nil {
			return strings.TrimSpace("add an app and link it to its store " + name(by))
		}
		return strings.TrimSpace("add the app " + name(by))
	case createsUnit:
		return strings.TrimSpace("create the ad unit " + name(call.Body))
	case mapsUnit:
		return "map an ad unit to another network"
	case mapsUnits:
		all, _ := call.Body["requests"].([]any)
		return fmt.Sprintf("map ad units to other networks, %d in all", len(all))
	case createsGroup:
		return strings.TrimSpace("create the mediation group " + name(call.Body))
	case changesGroup:
		for _, c := range call.Given {
			if strings.HasSuffix(c.Path, ".state") && c.Now == any(removed) {
				return "remove a line" + in
			}
		}
		return "change lines or ad units" + in
	case startsTest:
		return "start an experiment" + in
	case stopsTest:
		if call.Body["variantChoice"] == any(keepsControl) {
			return "end the experiment and keep the lines as they are" + in
		}
		return "end the experiment and keep its treatment" + in
	}
	return call.Op.ID
}

func createApp(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Account  string   `json:"account"`
		Platform string   `json:"platform"`
		Name     string   `json:"name"`
		Stores   []string `json:"stores"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	body := map[string]any{"platform": strings.ToUpper(a.Platform), "manualAppInfo": map[string]any{"displayName": a.Name}}
	if len(a.Stores) > 0 {
		if a.Platform != "android" {
			return module.PlanAnswer{}, growth.Refuse("stores is for an app on android.")
		}
		stores, err := publisher.Within("stores", a.Stores, stores)
		if err != nil {
			return module.PlanAnswer{}, err
		}
		body["linkedAppInfo"] = map[string]any{"androidAppStores": stores}
	}
	call, err := catalog.New(createsApp, map[string]string{"accountsId": a.Account}, nil, body)
	return planned(ctx, run, q, call, err)
}

// stores are those of Android that AdMob knows.
var stores = []string{
	"GOOGLE_PLAY_APP_STORE", "AMAZON_APP_STORE", "OPPO_APP_STORE", "SAMSUNG_APP_STORE", "VIVO_APP_STORE", "XIAOMI_APP_STORE",
}

func createAdUnit(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Account string   `json:"account"`
		App     string   `json:"app"`
		Name    string   `json:"name"`
		Format  string   `json:"format"`
		Types   []string `json:"types"`
		Amount  float64  `json:"reward_amount"`
		Item    string   `json:"reward_item"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	body := map[string]any{"appId": a.App, "displayName": a.Name, "adFormat": a.Format}
	if len(a.Types) > 0 {
		types, err := publisher.Within("types", a.Types, []string{"RICH_MEDIA", "VIDEO"})
		if err != nil {
			return module.PlanAnswer{}, err
		}
		body["adTypes"] = types
	}
	if a.Amount != 0 || a.Item != "" {
		if a.Format != "REWARDED" || a.Amount < 1 || a.Amount != float64(int64(a.Amount)) || a.Item == "" {
			return module.PlanAnswer{}, growth.Refuse("A reward is a whole number and an item, for an ad unit of the format REWARDED.")
		}
		body["rewardSettings"] = map[string]any{"unitAmount": fmt.Sprint(int64(a.Amount)), "unitType": a.Item}
	}
	call, err := catalog.New(createsUnit, map[string]string{"accountsId": a.Account}, nil, body)
	return planned(ctx, run, q, call, err)
}

func mapAdUnit(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Account string   `json:"account"`
		Unit    string   `json:"ad_unit"`
		Adapter string   `json:"adapter"`
		Name    string   `json:"name"`
		Values  []string `json:"values"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	values := map[string]any{}
	for i, one := range a.Values {
		name, value, is := strings.Cut(one, "=")
		if name = strings.TrimSpace(name); !is || name == "" || values[name] != nil {
			// What stands there may be a key, so it is not said again.
			return module.PlanAnswer{}, growth.Refuse("values has each as name=value, once, and number %d is none.", i+1)
		}
		values[name] = strings.TrimSpace(value)
	}
	body := map[string]any{"adapterId": a.Adapter, secret: values}
	if a.Name != "" {
		body["displayName"] = a.Name
	}
	call, err := catalog.New(mapsUnit, map[string]string{"accountsId": a.Account, "adUnitsId": a.Unit}, nil, body)
	return planned(ctx, run, q, call, err)
}

var amount = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^([0-9]{1,7})(?:\.([0-9]{1,6}))?$`) })

// micros is an amount such as 2.50 in millionths, as whole numbers alone can say it.
func micros(text string) (string, bool) {
	m := amount().FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	out := strings.TrimLeft(m[1]+m[2]+strings.Repeat("0", 6-len(m[2])), "0")
	return out, out != ""
}

// changeLine turns one line of a mediation group on or off, or changes its eCPM.
func changeLine(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Account string `json:"account"`
		Group   string `json:"group"`
		Line    string `json:"line"`
		State   string `json:"state"`
		Mode    string `json:"mode"`
		CPM     string `json:"cpm"`
	}
	var none module.PlanAnswer
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	if !lineID().MatchString(a.Line) || strings.HasPrefix(a.Line, "-") {
		return none, growth.Refuse("line is the number of a line, as mediation_groups lists it.")
	}
	line, mask := map[string]any{}, []string{}
	set := func(field, name, value string) {
		line[name] = value
		mask = append(mask, fmt.Sprintf("mediation_group_lines[%q].%s", a.Line, field))
	}
	if a.State != "" {
		set("state", "state", strings.ToUpper(a.State))
	}
	if a.CPM != "" {
		of, is := micros(a.CPM)
		if !is || a.Mode == "live" {
			return none, growth.Refuse("cpm is an amount in US dollars such as 2.50, of a line whose mode is manual.")
		}
		set("cpm_micros", "cpmMicros", of)
	}
	if a.Mode != "" {
		set("cpm_mode", "cpmMode", strings.ToUpper(a.Mode))
	}
	if len(mask) == 0 {
		return none, growth.Refuse("Say what is to change: state, cpm or mode.")
	}
	call, err := catalog.New(changesGroup, map[string]string{"accountsId": a.Account, "mediationGroupsId": a.Group},
		url.Values{"updateMask": {strings.Join(mask, ",")}}, map[string]any{groupLines: map[string]any{a.Line: line}})
	return planned(ctx, run, q, call, err)
}
