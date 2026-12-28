package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// mostHolders leaves room for what else an administrator reads: a plan has ten notes at the most.
const mostHolders = 7

// markKeyEvent has a property count an event as a key event.
func markKeyEvent(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Property string `json:"property"`
		Event    string `json:"event"`
		Count    string `json:"count"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	count := "ONCE_PER_EVENT"
	if a.Count == "once_per_session" {
		count = "ONCE_PER_SESSION"
	}
	call, err := catalog.New("analyticsadmin.properties.keyEvents.create", map[string]string{"propertiesId": a.Property}, nil,
		map[string]any{"eventName": a.Event, "countingMethod": count})
	return planned(ctx, run, q, call, err)
}

// change makes any other change of the tool's kind.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	return planned(ctx, run, q, call, err)
}

// planned is the plan of a call in the agent's properties.
func planned(ctx context.Context, run *module.Run, q module.PlanQuestion, call *growth.Call, err error) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	call, at, err := made(ctx, run, q.Agent.Scope, call, err)
	if err != nil {
		return none, err
	}
	if err = before(ctx, run, call); err != nil {
		return none, err
	}
	act := growth.Act{Call: call, To: says(call), Answer: map[string]string{"name": "name"}}
	if call.Op.ID == opens {
		act.To, act.Answer = "ask Google for a new account of Google Analytics", map[string]string{"ticket": "accountTicketId"}
	}
	if at != "" {
		act.Account = module.PlanAccount{ID: at, Name: at}
		if act.About, err = named(ctx, run, at); err != nil {
			return none, err
		}
		act.Account.Name = act.About
	}
	if thing := call.Path[last(call)]; thing != "" {
		act.Target = thing
	}
	if call.Op.Why != "" {
		act.Notes = append(act.Notes, call.Op.Why)
	}
	if _, is := bindings[call.Op.ID]; is {
		act.Notes = append(act.Notes, holders(call.Was)...)
	}
	return catalog.Plan(ctx, q.Tool, act)
}

// holders says who has each of these access bindings now, since the call names them by an ID
// alone.
func holders(was map[string]any) []string {
	all, _ := was["accessBindings"].([]any)
	var out []string
	for i, v := range all {
		if i == mostHolders {
			return append(out, fmt.Sprintf("%d more have one of these bindings.", len(all)-i))
		}
		one, _ := v.(map[string]any)
		roles, _ := one["roles"].([]any)
		var has []string
		for _, r := range roles {
			has = append(has, strings.TrimPrefix(fmt.Sprint(r), "predefinedRoles/"))
		}
		out = append(out, growth.Line(fmt.Sprintf("%v has %s now.", one["user"], strings.Join(has, ", ")), 300))
	}
	return out
}

// named is a property or an account in the words of a person: its name and its number.
func named(ctx context.Context, run *module.Run, at string) (string, error) {
	all, err := known(ctx, run.HTTP(asReader))
	if err != nil {
		return "", growth.Told(err, catalog.At)
	}
	kind, id, _ := strings.Cut(at, "/")
	name := all[id].Name
	if kind == "accounts" {
		for _, p := range all {
			if p.Account == id {
				name = p.AccountName
			}
		}
	}
	if name == "" {
		return at, nil
	}
	return growth.Line(name, 160) + " (" + at + ")", nil
}

// last is the name of the last thing in a method's address, which it changes.
func last(call *growth.Call) string {
	at := call.Op.URL
	i := strings.LastIndexByte(at, '{')
	if i < 0 {
		return ""
	}
	name, _, _ := strings.Cut(at[i+1:], "}")
	return name
}

// Verbs of methods, in the words of a question. Any other is said by its own name.
var verbs = map[string]string{
	"create": "create", "patch": "change", "delete": "delete", "archive": "archive", "approve": "approve", "cancel": "cancel",
	"reorder": "reorder", "batchCreate": "create", "batchUpdate": "change", "batchDelete": "delete",
}

// Sentences of the methods that say more than what they are done to.
var sentences = map[string]string{
	"acknowledgeUserDataCollection":     "say that your company has its users' consent to collect their data",
	"createRollupProperty":              "create a roll-up property",
	"provisionSubproperty":              "create a subproperty",
	"submitUserDeletion":                "have Google delete what it has of a user",
	"updateAttributionSettings":         "change how it counts what led to a key event",
	"updateDataRedactionSettings":       "change what a data stream leaves out of what it collects",
	"updateDataRetentionSettings":       "change how long Google keeps its data",
	"updateEnhancedMeasurementSettings": "change what a data stream measures by itself",
	"updateGoogleSignalsSettings":       "change whether Google signals is on",
	"updateReportingIdentitySettings":   "change how it tells its users apart",
}

// says is what a call does, as the middle of the question that an administrator reads. What it
// is done in stands above the change.
func says(call *growth.Call) string {
	parts := strings.Split(call.Op.ID, ".")
	verb, of := parts[len(parts)-1], parts[len(parts)-2]
	if s := sentences[verb]; s != "" {
		return s
	}
	what := words(strings.TrimSuffix(of, "s"))
	if strings.HasSuffix(of, "ies") {
		what = words(strings.TrimSuffix(of, "ies") + "y")
	}
	act := verbs[verb]
	switch {
	case act == "":
		return verb + " of " + what
	case strings.HasPrefix(verb, "batch"):
		requests, _ := call.Field("requests").([]any)
		return fmt.Sprintf("%s %d of its %ss", act, len(requests), what)
	case verb == "reorder":
		return "reorder its " + what + "s"
	}
	name := ""
	for _, of := range []map[string]any{call.Was, call.Body} {
		for _, field := range []string{"displayName", "eventName", "user", "title", "parameterName"} {
			if v, is := growth.Lookup(of, field).(string); is && name == "" {
				name = v
			}
		}
	}
	if name == "" {
		name = call.Path[last(call)]
		if verb == "create" {
			name = ""
		}
	}
	if name == "" {
		article := "a "
		if strings.ContainsRune("aeiouAEIOU", rune(what[0])) {
			article = "an "
		}
		return act + " " + article + what
	}
	return act + " the " + what + " " + growth.Line(name, 80)
}

// words takes a name such as customDimension apart. Products of Google's keep theirs.
func words(name string) string {
	for from, to := range map[string]string{
		"displayVideo360Advertiser": "Display & Video 360 advertiser ", "searchAds360": "Search Ads 360 ", "googleAds": "Google Ads ",
		"adSense": "AdSense ", "bigQuery": "BigQuery ", "firebase": "Firebase ", "sKAdNetworkConversionValueSchema": "SKAdNetwork schema",
	} {
		if rest, is := strings.CutPrefix(name, from); is {
			return strings.TrimSpace(to + apart(rest))
		}
	}
	return apart(name)
}

func apart(name string) string {
	var out strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) && i > 0 {
			out.WriteByte(' ')
		}
		out.WriteRune(unicode.ToLower(r))
	}
	return out.String()
}
