package ads

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// text is JSON as the body of a call is read.
func text(t *testing.T, s string) map[string]any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var out map[string]any
	if err := d.Decode(&out); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return out
}

// calling is a call of a method in the shop's ad account.
func calling(t *testing.T, id, body string) *growth.Call {
	t.Helper()
	op, there := catalog.Find(prefix + id)
	if !there {
		t.Fatalf("there is no method %s", id)
	}
	path := map[string]string{}
	for _, part := range strings.Split(op.URL, "{")[1:] {
		name, _, _ := strings.Cut(part, "}")
		path[name] = "5"
		if name == "customersId" {
			path[name] = shop
		}
	}
	call, err := catalog.New(op.ID, path, nil, text(t, body))
	if err != nil {
		t.Fatal(err)
	}
	return call
}

// now is what there is as a call is judged: the fields of each thing, by its name, as JSON without
// the braces around it.
type now map[string]string

func judged(t *testing.T, id, body string, is now) (ruled, error) {
	t.Helper()
	call := calling(t, id, body)
	all, err := parse(call)
	if err != nil {
		return ruled{}, err
	}
	l := live{}
	for name, fields := range is {
		l[name] = object(snaked(text(t, "{"+fields+"}")))
	}
	return judge(call, all, l)
}

type verdict struct {
	id, body string
	now      now
	want     growth.Class
}

func hold(t *testing.T, verdicts map[string]verdict) {
	t.Helper()
	for name, one := range verdicts {
		r, err := judged(t, one.id, one.body, one.now)
		if err != nil || r.class != one.want {
			t.Errorf("%s is %v, %v; want %v", name, r.class, err, one.want)
		}
	}
}

const (
	campaigns = "customers.campaigns.mutate"
	budgets   = "customers.campaignBudgets.mutate"
	groups    = "customers.adGroups.mutate"
	keywords  = "customers.adGroupCriteria.mutate"
	targets   = "customers.campaignCriteria.mutate"
	anything  = "customers.googleAds.mutate"
	applies   = "customers.recommendations.apply"
	follows   = "customers.recommendationSubscriptions.mutateRecommendationSubscription"

	keyword = "customers/" + shop + "/adGroupCriteria/5~6"
	place   = "customers/" + shop + "/campaignCriteria/5~7"
)

// WHAT IS TURNED ON SPENDS, AND A PAUSE IS HARMLESS. A campaign that says nothing of its status is
// served, and a field that no rule names has the highest class of its family.
func TestTurningOnSpends(t *testing.T) {
	off := now{running: `"status": "PAUSED", "networkSettings": {"targetContentNetwork": false}`}
	hold(t, map[string]verdict{
		"made with no status":  {campaigns, making(`"name": "x"`), off, spend},
		"made paused":          {campaigns, making(`"status": "PAUSED"`), off, operate},
		"turned on":            {campaigns, updating(running, "status", `"status": "ENABLED"`), off, spend},
		"paused":               {campaigns, updating(running, "status", `"status": "PAUSED"`), off, operate},
		"removed":              {campaigns, removing(running), off, admin},
		"renamed":              {campaigns, updating(running, "name", `"name": "y"`), off, operate},
		"a field of no rule":   {campaigns, updating(running, "someNewField", `"someNewField": 1`), off, admin},
		"a network turned on":  {campaigns, updating(running, "networkSettings.targetContentNetwork", `"networkSettings": {"targetContentNetwork": true}`), off, spend},
		"seen by customers":    {campaigns, updating(running, "brandGuidelines", `"brandGuidelines": {}`), off, public},
		"without a mask":       {campaigns, `{"operations": [{"update": {"resourceName": "` + running + `", "name": "y", "status": "ENABLED"}}]}`, off, spend},
		"nothing in its mask":  {campaigns, updating(running, "", ""), off, read},
		"an ad turned on":      {"customers.adGroupAds.mutate", updating("customers/"+shop+"/adGroupAds/5~6", "status", `"status": "ENABLED"`), nil, spend},
		"an ad removed":        {"customers.adGroupAds.mutate", removing("customers/" + shop + "/adGroupAds/5~6"), nil, public},
		"an ad's words":        {"customers.ads.mutate", updating("customers/"+shop+"/ads/6", "responsiveSearchAd.headlines", `"responsiveSearchAd": {"headlines": [{"text": "New"}]}`), nil, public},
		"an asset made":        {"customers.assets.mutate", making(`"textAsset": {"text": "New"}`), nil, operate},
		"an asset shown":       {"customers.campaignAssets.mutate", making(`"campaign": "` + running + `"`), nil, public},
		"a label of one class": {"customers.campaignLabels.mutate", making(`"campaign": "` + running + `"`), nil, operate},
		"an ad past it too":    {"customers.adGroupAds.mutate", `{"operations": [{"create": {"status": "PAUSED"}, "policyValidationParameter": {}}]}`, nil, public},
		"past Google's policy": {"customers.assetGroupSignals.mutate", `{"operations": [{"create": {}, "exemptPolicyViolationKeys": [{}]}]}`, nil, public},
	})
}

// A HIGHER AMOUNT SPENDS AND A LOWER ONE IS HARMLESS, by what it is now, and the other way round
// for the return that is asked of what is spent. What nobody could read counts as the higher.
func TestARaiseSpends(t *testing.T) {
	amount := func(v string) string { return updating(large, "amountMicros", `"amountMicros": `+v) }
	is := now{large: `"amountMicros": "5000000"`}
	roas := func(v string) string {
		return updating(running, "targetRoas.targetRoas", `"targetRoas": {"targetRoas": `+v+`}`)
	}
	asks := now{running: `"biddingStrategyType": "TARGET_ROAS", "targetRoas": {"targetRoas": 4.0}`}
	hold(t, map[string]verdict{
		"a budget raised":               {budgets, amount(`"6000000"`), is, spend},
		"a budget raised by a number":   {budgets, amount(`6000000`), is, spend},
		"a budget lowered":              {budgets, amount(`"4000000"`), is, operate},
		"a budget that nobody read":     {budgets, amount(`"4000000"`), nil, spend},
		"a budget to what is no number": {budgets, amount(`"lots"`), is, spend},
		"a budget without an amount":    {budgets, updating(large, "amountMicros", ""), is, spend},
		"a target return lowered":       {campaigns, roas("3"), asks, spend},
		"a target return raised":        {campaigns, roas("5"), asks, operate},
		"an end put off":                {campaigns, updating(running, "endDateTime", `"endDateTime": "2027-02-01 00:00:00"`), now{running: `"endDateTime": "2027-01-01 00:00:00"`}, spend},
		"an end brought forward":        {campaigns, updating(running, "endDateTime", `"endDateTime": "2026-12-31"`), now{running: `"endDateTime": "2027-01-01 00:00:00", "campaignBudget": "` + large + `"`, large: `"amountMicros": "5"`}, operate},
		"an end where there was none":   {campaigns, updating(running, "endDateTime", `"endDateTime": "2027-02-01"`), now{running: `"campaignBudget": "` + large + `"`, large: `"amountMicros": "5"`}, operate},
		"an end taken away":             {campaigns, updating(running, "endDateTime", ""), now{running: `"endDateTime": "2027-01-01 00:00:00"`}, spend},
		"a start brought forward":       {campaigns, updating(running, "startDateTime", `"startDateTime": "2026-12-31"`), now{running: `"startDateTime": "2027-01-01"`}, spend},
		"one more limit on how often":   {campaigns, updating(running, "frequencyCaps", `"frequencyCaps": [{"cap": 3}, {"cap": 9}]`), now{running: `"frequencyCaps": [{"cap": 3}]`}, operate},
		"another limit on how often":    {campaigns, updating(running, "frequencyCaps", `"frequencyCaps": [{"cap": 5}, {"cap": 9}]`), now{running: `"frequencyCaps": [{"cap": 3}]`}, spend},
		"a filter switched off":         {groups, updating(group, "excludeDemographicExpansion", `"excludeDemographicExpansion": false`), now{group: `"excludeDemographicExpansion": true`}, spend},
	})
}

// A SHORTER TIME PUTS A TOTAL BUDGET INTO FEWER DAYS, so an administrator is asked for it, and for
// one of a budget that nobody could read. A budget for each day stays what it is.
func TestATotalBudgetInLessTime(t *testing.T) {
	is := func(budget string) now {
		out := now{running: `"startDateTime": "2027-01-01 00:00:00", "endDateTime": "2027-12-31 00:00:00", "campaignBudget": "` + large + `"`}
		if budget != "" {
			out[large] = budget
		}
		return out
	}
	end := updating(running, "endDateTime", `"endDateTime": "2027-01-02 00:00:00"`)
	start := updating(running, "startDateTime", `"startDateTime": "2027-12-30 00:00:00"`)
	hold(t, map[string]verdict{
		"an earlier end of a total":        {campaigns, end, is(`"totalAmountMicros": "9000000"`), spend},
		"a later start of a total":         {campaigns, start, is(`"totalAmountMicros": "9000000"`), spend},
		"an earlier end of a daily one":    {campaigns, end, is(`"amountMicros": "5000000"`), operate},
		"a later start of a daily one":     {campaigns, start, is(`"amountMicros": "5000000"`), operate},
		"an earlier end of nobody knows":   {campaigns, end, is(""), spend},
		"another name of one with a total": {campaigns, updating(running, "name", `"name": "y"`), is(`"totalAmountMicros": "9000000"`), operate},
	})
}

// A VALUE THAT IS SET WHERE NONE WAS NARROWS ONLY WHERE NONE MEANS NO LIMIT. A keyword without a
// bid of its own has its group's, so one of its own may be more.
func TestAValueWhereNoneWas(t *testing.T) {
	cpa := func(strategy string) now {
		return now{running: `"biddingStrategyType": "TARGET_CPA", "targetCpa": {"targetCpaMicros": "5000000"}` + strategy}
	}
	lower := updating(running, "targetCpa.targetCpaMicros", `"targetCpa": {"targetCpaMicros": "1"}`)
	hold(t, map[string]verdict{
		"a keyword's own bid":     {keywords, updating(keyword, "cpcBidMicros", `"cpcBidMicros": "1"`), now{keyword: `"negative": false`}, spend},
		"a keyword's modifier":    {keywords, updating(keyword, "bidModifier", `"bidModifier": 0.5`), now{keyword: `"negative": false`}, spend},
		"a floor":                 {campaigns, updating(running, "targetCpa.cpcBidFloorMicros", `"targetCpa": {"cpcBidFloorMicros": "1"}`), cpa(""), spend},
		"a ceiling":               {campaigns, updating(running, "targetCpa.cpcBidCeilingMicros", `"targetCpa": {"cpcBidCeilingMicros": "1"}`), cpa(""), operate},
		"a cost for each sale":    {campaigns, updating(running, "maximizeConversions.targetCpaMicros", `"maximizeConversions": {"targetCpaMicros": "1"}`), now{running: `"biddingStrategyType": "MAXIMIZE_CONVERSIONS"`}, operate},
		"a target return":         {campaigns, updating(running, "targetRoas.targetRoas", `"targetRoas": {"targetRoas": 4.0}`), now{running: `"biddingStrategyType": "TARGET_ROAS"`}, operate},
		"a lower target":          {campaigns, lower, cpa(""), operate},
		"one instead of a shared": {campaigns, lower, cpa(`, "biddingStrategy": "customers/` + shop + `/biddingStrategies/3"`), spend},
		"another strategy":        {campaigns, lower, now{running: `"biddingStrategyType": "MANUAL_CPC"`}, spend},
		"a shared one, not read":  {campaigns, updating(running, "biddingStrategy", `"biddingStrategy": "customers/`+shop+`/biddingStrategies/3"`), nil, spend},
	})
}

// AN EXCLUSION THAT IS ADDED NARROWS, AND ONE THAT GOES WIDENS. Whether something is an exclusion
// is what it was made as: Google passes over what an update says of it.
func TestAnExclusionNarrows(t *testing.T) {
	not, is := now{keyword: `"negative": true`, place: `"negative": true`}, now{keyword: `"negative": false`, place: `"negative": false`}
	on, off := updating(keyword, "status", `"status": "ENABLED", "negative": true`), updating(keyword, "status", `"status": "PAUSED", "negative": true`)
	hold(t, map[string]verdict{
		"an exclusion made":             {keywords, making(`"negative": true`), nil, operate},
		"a keyword made":                {keywords, making(`"keyword": {"text": "shoes"}`), nil, spend},
		"an exclusion removed":          {keywords, removing(keyword), not, spend},
		"a keyword removed":             {keywords, removing(keyword), is, admin},
		"one that nobody read":          {keywords, removing(keyword), nil, admin},
		"a keyword on, called negative": {keywords, on, is, spend},
		"a keyword paused, called so":   {keywords, off, is, operate},
		"an exclusion turned on":        {keywords, on, not, operate},
		"an exclusion paused":           {keywords, off, not, spend},
		"on, and nobody read it":        {keywords, on, nil, spend},
		"a word off a list":             {"customers.sharedCriteria.mutate", removing("customers/" + shop + "/sharedCriteria/5~6"), nil, spend},
		"the last place removed":        {targets, removing(place), now{place: `"negative": false, "type": "LOCATION"`}, spend},
	})
}

// A DEVICE THAT IS BID LESS FOR IS NO WIDER TARGET, and a country at a low bid is one.
func TestACampaignsTargets(t *testing.T) {
	hold(t, map[string]verdict{
		"a country at 0.9":        {targets, making(`"campaign": "` + running + `", "location": {"geoTargetConstant": "geoTargetConstants/2840"}, "bidModifier": 0.9`), nil, spend},
		"a language":              {targets, making(`"language": {"languageConstant": "languageConstants/1000"}, "bidModifier": 1.0`), nil, spend},
		"a device at 0.5":         {targets, making(`"campaign": "` + running + `", "device": {"type": "MOBILE"}, "bidModifier": 0.5`), nil, operate},
		"a device at 1.2":         {targets, making(`"device": {"type": "MOBILE"}, "bidModifier": 1.2`), nil, spend},
		"a device and a place":    {targets, making(`"device": {"type": "MOBILE"}, "bidModifier": 0.5, "location": {}`), nil, spend},
		"a country kept out":      {targets, making(`"location": {}, "negative": true`), nil, operate},
		"a device at no modifier": {targets, making(`"device": {"type": "MOBILE"}`), nil, spend},
	})
}

// ONLY A NAME LOWERS. Google takes the number of an enum as well, and a text with one, so whatever
// is not the harmless name may be the one that costs more.
func TestOnlyANameLowers(t *testing.T) {
	automation := func(v string) string {
		return updating(running, "assetAutomationSettings", `"assetAutomationSettings": [{"assetAutomationType": "TEXT_ASSET_AUTOMATION", "assetAutomationStatus": `+v+`}]`)
	}
	follow := "customers/" + shop + "/recommendationSubscriptions/KEYWORD"
	for _, v := range []string{`"2"`, `2`, `"enabled"`, `"paused"`, `"Paused"`, `"opted_in"`, `null`} {
		hold(t, map[string]verdict{
			"a campaign set to " + v:             {campaigns, updating(running, "status", `"status": `+v), now{running: `"status": "PAUSED"`}, spend},
			"a keyword set to " + v:              {keywords, updating(keyword, "status", `"status": `+v), now{keyword: `"negative": false`}, spend},
			"an exclusion set to " + v:           {targets, updating(place, "status", `"status": `+v), now{place: `"negative": true`}, spend},
			"what Google may do, set to " + v:    {follows, updating(follow, "status", `"status": `+v), nil, spend},
			"how a budget is spent, set to " + v: {budgets, updating(large, "deliveryMethod", `"deliveryMethod": `+v), now{large: `"deliveryMethod": "STANDARD"`}, spend},
			"who is reached, set to " + v:        {campaigns, updating(running, "geoTargetTypeSetting.positiveGeoTargetType", `"geoTargetTypeSetting": {"positiveGeoTargetType": `+v+`}`), now{running: ``}, spend},
			"texts by Google, set to " + v:       {campaigns, automation(v), now{running: ``}, public},
		})
	}
	hold(t, map[string]verdict{
		"what Google may do, paused": {follows, updating(follow, "status", `"status": "PAUSED"`), nil, operate},
		"texts by Google, off":       {campaigns, automation(`"OPTED_OUT"`), now{running: ``}, operate},
		"a network set to a text":    {campaigns, updating(running, "networkSettings.targetContentNetwork", `"networkSettings": {"targetContentNetwork": "true"}`), now{running: `"networkSettings": {"targetContentNetwork": false}`}, spend},
		"a network set to nothing":   {campaigns, updating(running, "networkSettings.targetContentNetwork", ""), now{running: `"networkSettings": {"targetContentNetwork": false}`}, spend},
	})
}

// An automation that a list leaves out takes Google's default, which may be on.
func TestAnAutomationThatAListLeavesOut(t *testing.T) {
	out := now{running: `"assetAutomationSettings": [{"assetAutomationType": "TEXT_ASSET_AUTOMATION", "assetAutomationStatus": "OPTED_OUT"}]`}
	hold(t, map[string]verdict{
		"left out": {campaigns, updating(running, "assetAutomationSettings", `"assetAutomationSettings": []`), out, public},
		"kept":     {campaigns, updating(running, "assetAutomationSettings", `"assetAutomationSettings": [{"assetAutomationType": "TEXT_ASSET_AUTOMATION", "assetAutomationStatus": "OPTED_OUT"}]`), out, operate},
	})
}

// A CAMPAIGN THAT MOVES TO ANOTHER BUDGET is harmless only where that gives no more than the one
// it leaves, and nobody else has that one.
func TestAnotherBudget(t *testing.T) {
	moves := func(from, to string) verdict {
		return verdict{campaigns, updating(running, "campaignBudget", `"campaignBudget": "`+small+`"`), now{running: `"campaignBudget": "` + large + `"`, large: from, small: to}, 0}
	}
	alone := `"amountMicros": "100", "referenceCount": "1"`
	for name, one := range map[string]struct {
		verdict
		want growth.Class
	}{
		"a smaller one":        {moves(alone, `"amountMicros": "1"`), operate},
		"a larger one":         {moves(alone, `"amountMicros": "120"`), spend},
		"a smaller one in all": {moves(alone, `"amountMicros": "1", "totalAmountMicros": "50"`), operate},
		"a larger one in all":  {moves(alone, `"amountMicros": "1", "totalAmountMicros": "140"`), spend},
		"one that another has": {moves(`"amountMicros": "100", "referenceCount": "2"`, `"amountMicros": "1"`), spend},
		"one that had a total": {moves(alone+`, "totalAmountMicros": "60"`, `"amountMicros": "1"`), spend},
	} {
		one.verdict.want = one.want
		hold(t, map[string]verdict{name: one.verdict})
	}
	hold(t, map[string]verdict{"one that nobody read": {campaigns, updating(running, "campaignBudget", `"campaignBudget": "`+small+`"`), now{running: `"campaignBudget": "` + large + `"`}, spend}})
}

// What a conversion is worth makes Google bid more for it.
func TestWhatAConversionIsWorth(t *testing.T) {
	rule, action, set := "customers/"+shop+"/conversionValueRules/3", "customers/"+shop+"/conversionActions/4", "customers/"+shop+"/conversionValueRuleSets/5"
	rules, actions := "customers.conversionValueRules.mutate", "customers.conversionActions.mutate"
	is := now{rule: `"action": {"value": 2.0}`, action: `"valueSettings": {"defaultValue": 10.0}`}
	hold(t, map[string]verdict{
		"a rule made":            {rules, making(`"action": {}`), nil, spend},
		"a rule made paused":     {rules, making(`"status": "PAUSED"`), nil, operate},
		"a value raised":         {rules, updating(rule, "action.value", `"action": {"value": 3}`), is, spend},
		"a value lowered":        {rules, updating(rule, "action.value", `"action": {"value": 1}`), is, operate},
		"a rule turned on":       {rules, updating(rule, "status", `"status": "ENABLED"`), is, spend},
		"other rules in a set":   {"customers.conversionValueRuleSets.mutate", updating(set, "conversionValueRules", `"conversionValueRules": ["`+rule+`"]`), nil, spend},
		"a default raised":       {actions, updating(action, "valueSettings.defaultValue", `"valueSettings": {"defaultValue": 20.0}`), is, spend},
		"a default lowered":      {actions, updating(action, "valueSettings.defaultValue", `"valueSettings": {"defaultValue": 5.0}`), is, operate},
		"always the default":     {actions, updating(action, "valueSettings.alwaysUseDefaultValue", `"valueSettings": {"alwaysUseDefaultValue": true}`), is, spend},
		"an action with a value": {actions, making(`"valueSettings": {"defaultValue": 1.0}`), nil, spend},
		"an action renamed":      {actions, updating(action, "name", `"name": "x"`), is, operate},
	})
}

// A LIMIT ON WHAT THE ACCOUNT IS BILLED is compared with the one that holds.
func TestAnAccountsBudget(t *testing.T) {
	budget := "customers/" + shop + "/accountBudgets/8"
	asks := func(fields string) verdict {
		return verdict{"customers.accountBudgetProposals.mutate", `{"operation": {"create": {"accountBudget": "` + budget + `", ` + fields + `}}}`,
			now{budget: `"approvedSpendingLimitMicros": "100", "approvedEndDateTime": "2027-01-01 00:00:00"`}, 0}
	}
	for name, one := range map[string]struct {
		verdict
		want growth.Class
	}{
		"a new one":     {asks(`"proposalType": "CREATE"`), spend},
		"ended":         {asks(`"proposalType": "END"`), admin},
		"of no type":    {asks(`"proposalType": 2`), admin},
		"lower":         {asks(`"proposalType": "UPDATE", "proposedSpendingLimitMicros": "50", "proposedEndDateTime": "2027-01-01 00:00:00"`), operate},
		"higher":        {asks(`"proposalType": "UPDATE", "proposedSpendingLimitMicros": "150", "proposedEndDateTime": "2027-01-01 00:00:00"`), spend},
		"for longer":    {asks(`"proposalType": "UPDATE", "proposedSpendingLimitMicros": "50", "proposedEndDateTime": "2027-02-01 00:00:00"`), spend},
		"without limit": {asks(`"proposalType": "UPDATE", "proposedSpendingLimitType": "INFINITE"`), spend},
	} {
		one.verdict.want = one.want
		hold(t, map[string]verdict{name: one.verdict})
	}
}

// A MUTATE IS AS HIGH AS THE HIGHEST THING IN IT, wherever that stands, and can cost more whatever
// else it does.
func TestTheHighestOfAllCounts(t *testing.T) {
	of := func(kinds ...string) string { return `{"mutateOperations": [` + strings.Join(kinds, ", ") + `]}` }
	pause := `{"campaignOperation": {"update": {"resourceName": "` + running + `", "status": "PAUSED"}, "updateMask": "status"}}`
	budget := `{"campaignBudgetOperation": {"create": {"amountMicros": "1"}}}`
	starts := `{"campaignOperation": {"create": {"status": "ENABLED"}}}`
	raise := `{"campaignBudgetOperation": {"update": {"resourceName": "` + large + `", "amountMicros": "900000000000"}, "updateMask": "amountMicros"}}`
	gone := `{"adGroupOperation": {"remove": "` + group + `"}}`
	is := now{large: `"amountMicros": "1000000"`, running: `"status": "PAUSED"`, group: `"status": "PAUSED"`}
	for name, one := range map[string]struct {
		id, body      string
		class         growth.Class
		spends, final bool
	}{
		"a budget and what runs on it": {anything, of(budget, starts), spend, true, false},
		"a start before a pause":       {anything, of(starts, pause), spend, true, false},
		"a pause":                      {anything, of(pause), operate, false, false},
		"a raise beside a removal":     {anything, of(raise, gone), admin, true, true},
		"a removal":                    {anything, of(gone), admin, false, true},
		"on, and a field of no rule":   {campaigns, updating(running, "status,someNewField", `"status": "ENABLED", "someNewField": 1`), admin, true, false},
		"a group on, and such a field": {groups, updating(group, "status,someNewField", `"status": "ENABLED", "someNewField": 1`), admin, true, false},
		"a field of no rule by itself": {campaigns, updating(running, "someNewField", `"someNewField": 1`), admin, false, false},
		"a batch job":                  {"customers.batchJobs.mutate", `{"operation": {"create": {}}}`, operate, false, false},
		"a batch job that goes":        {"customers.batchJobs.mutate", `{"operation": {"remove": "customers/` + shop + `/batchJobs/6"}}`, admin, false, true},
		"a booking":                    {anything, of(`{"bookCampaignsOperation": {"quoteId": "1"}}`), admin, false, false},
	} {
		r, err := judged(t, one.id, one.body, is)
		if err != nil || r.class != one.class || r.spends != one.spends || r.final != one.final {
			t.Errorf("%s is %v, spends %v, final %v, %v", name, r.class, r.spends, r.final, err)
		}
	}
	_, err := judged(t, anything, of(`{"mysteryOperation": {"create": {}}}`), nil)
	growthtest.Refused(t, err, "has a mysteryOperation in it, which Crewlet does not know")
}

// WHAT CAN COST MORE AND NAMES NO AMOUNT takes an administrator's level, since no limit holds it.
// An experiment that becomes campaigns names the budget of each.
func TestWhatNamesNoAmount(t *testing.T) {
	for _, id := range []string{"customers.batchJobs.run", "customers.incentives.applyIncentive", "customers.reservations.bookCampaigns", "customers.campaignDrafts.promote",
		"customers.experiments.scheduleExperiment", "customers.experiments.promoteExperiment", "customers.localServicesLeads.provideLeadFeedback"} {
		if r, err := judged(t, id, `{}`, nil); err != nil || r.class != admin || r.spends {
			t.Errorf("%s is %v, spends %v, %v", id, r.class, r.spends, err)
		}
	}
	ends := "customers.experiments.graduateExperiment"
	r, err := judged(t, ends, `{"campaignBudgetMappings": [{"experimentCampaign": "`+stopped+`", "campaignBudget": "`+idle+`"}]}`, nil)
	if err != nil || r.class != spend || len(r.all) != 1 || r.all[0].name != stopped || r.all[0].object["campaign_budget"] != idle || r.all[0].object["status"] != "ENABLED" {
		t.Errorf("an experiment is measured as %+v, %v", r, err)
	}
	for _, body := range []string{`{}`, `{"campaignBudgetMappings": [{"experimentCampaign": "` + stopped + `"}]}`, `{"campaignBudgetMappings": [{"experimentCampaign": "` + idle + `", "campaignBudget": "` + idle + `"}]}`} {
		if _, err = judged(t, ends, body, nil); err == nil {
			t.Errorf("%s is measured", body)
		}
	}
	for _, r := range kinds() {
		if r.rule == "" && r.least == spend {
			t.Errorf("%s spends, and nothing says how much", r.id)
		}
	}
	for _, op := range operations() {
		if op.Class == spend && op.ID != graduates {
			t.Errorf("%s spends, and nothing says how much", op.ID)
		}
	}
}

// A RECOMMENDATION IS HELD BY THE BUDGET THAT IT SETS, as that is now. Where it names none, Google
// picks the amount, and no limit holds that.
func TestARecommendation(t *testing.T) {
	one := "customers/" + shop + "/recommendations/abc"
	apply := func(params string) string { return `{"operations": [{"resourceName": "` + one + `"` + params + `}]}` }
	of := func(kind string) now { return now{one: `"type": "` + kind + `"`} }
	on := func(kind string) now {
		return now{one: `"type": "` + kind + `", "campaignBudget": "` + large + `"`, large: `"amountMicros": "5000000"`}
	}
	amount := func(v string) string { return apply(`, "campaignBudget": {"newBudgetAmountMicros": "` + v + `"}`) }
	for name, is := range map[string]struct {
		body   string
		now    now
		class  growth.Class
		spends bool
		counts int
	}{
		"a higher budget":             {amount("900000000000"), on("CAMPAIGN_BUDGET"), spend, true, 1},
		"a lower budget":              {amount("1000000"), on("CAMPAIGN_BUDGET"), operate, false, 1},
		"what Google thinks":          {apply(""), on("CAMPAIGN_BUDGET"), admin, false, 0},
		"a budget that nobody read":   {amount("1"), of("CAMPAIGN_BUDGET"), admin, false, 0},
		"a keyword":                   {apply(""), of("KEYWORD"), spend, true, 0},
		"a keyword with a budget":     {amount("1"), of("KEYWORD"), admin, false, 0},
		"a budget moved":              {apply(`, "moveUnusedBudget": {"budgetMicrosToMove": "1"}`), on("MOVE_UNUSED_BUDGET"), admin, false, 0},
		"a type that nobody knows":    {apply(""), of("SOMETHING_NEW"), admin, false, 0},
		"one that nobody read":        {apply(""), nil, admin, false, 0},
		"an ad":                       {apply(""), of("RESPONSIVE_SEARCH_AD"), public, false, 0},
		"an ad and a lower budget":    {amount("1000000"), on("RESPONSIVE_SEARCH_AD"), public, false, 1},
		"no more than how ads rotate": {apply(""), of("OPTIMIZE_AD_ROTATION"), operate, false, 0},
	} {
		r, err := judged(t, applies, is.body, is.now)
		if err != nil || r.class != is.class || r.spends != is.spends || len(r.all) != is.counts {
			t.Errorf("%s is %v, spends %v, counts %d, %v", name, r.class, r.spends, len(r.all), err)
		}
	}
	if _, err := judged(t, applies, `{}`, nil); err == nil {
		t.Error("one that names no recommendation is judged")
	}
	for kind, want := range map[string]growth.Class{"CAMPAIGN_BUDGET": admin, "TARGET_CPA_OPT_IN": admin, "KEYWORD": spend, "RESPONSIVE_SEARCH_AD": public, "OPTIMIZE_AD_ROTATION": operate, "SOMETHING_NEW": admin} {
		hold(t, map[string]verdict{"letting Google do " + kind: {follows, making(`"type": "` + kind + `", "status": "ENABLED"`), nil, want}})
	}
}

// A MASK NAMES EACH FIELD, or neither a rule nor a limit could say what it changes.
func TestAMaskNamesFields(t *testing.T) {
	for _, mask := range []string{"*", "amountMicros,*", "campaign.*", "amount micros", ".amountMicros"} {
		_, err := judged(t, budgets, updating(large, mask, `"amountMicros": "900000000000"`), nil)
		growthtest.Refused(t, err, "An updateMask names each field by itself")
	}
	for _, body := range []string{`{}`, `{"operations": []}`, `{"operations": [{}]}`, `{"operations": [{"create": {}, "remove": "` + large + `"}]}`,
		`{"operations": [{"update": {}, "create": {}}]}`, `{"mutateOperations": [{"campaignBudgetOperation": {"create": {}}}]}`} {
		if _, err := judged(t, budgets, body, nil); err == nil {
			t.Errorf("%s is judged", body)
		}
	}
}

// EVERY RESOURCE THAT A BODY NAMES IS SEEN, at any depth, and an ad account that is named by
// itself too.
func TestEveryNameInABodyIsSeen(t *testing.T) {
	got := namesIn(text(t, `{"operations": [{"create": {"campaign": "customers/9999999999/campaigns/7", "clientCustomer": "customers/1", "name": "customers"}}, {"remove": "`+group+`"}]}`), "")
	want := []named{{"operations.create.campaign", "customers/9999999999/campaigns/7"}, {"operations.create.client_customer", "customers/1"}, {"operations.remove", group}}
	if !slices.Equal(got, want) {
		t.Errorf("it sees %v", got)
	}
}

// A RULE THAT COMPARES IS AT ITS HIGHEST WHERE NOBODY KNOWS WHAT IS THERE, also one that takes a
// thing without the field for one without a limit.
func TestARuleThatHasNothingToCompare(t *testing.T) {
	for name, after := range map[how]any{
		raise: json.Number("1"), lower: json.Number("9"), on: false, off: true, earlier: "2027-01-31", later: "2027-01-31", grows: []any{"a"},
	} {
		r := rule{how: name, hi: spend, lo: operate, unbounded: true}
		if got := r.classOf(nil, after, true); got != spend {
			t.Errorf("rule %d is %v with nothing to compare", name, got)
		}
	}
}

// EVERY RULE THAT A METHOD NAMES IS THERE, what a mutate of anything may hold is known by its
// kind, and what may name another ad account takes an administrator's level.
func TestTheTableIsWhole(t *testing.T) {
	rules := families()
	special := []string{"", "mutate", "batch", "recommendation"}
	seen := map[string]bool{}
	for _, op := range operations() {
		if seen[op.ID] {
			t.Errorf("%s is there twice", op.ID)
		}
		seen[op.ID] = true
		rule := ruleOf(op.ID)
		if _, there := rules[rule]; !there && !slices.Contains(special, rule) {
			t.Errorf("%s has the rule %q, which nobody wrote", op.ID, rule)
		}
		if (op.Most > op.Class) != (rule != "") {
			t.Errorf("%s has the classes %v to %v and the rule %q", op.ID, op.Class, op.Most, rule)
		}
		if joins[op.ID] != "" && op.Class != admin {
			t.Errorf("%s may name another ad account and is %v", op.ID, op.Class)
		}
		id := strings.TrimPrefix(op.ID, prefix)
		_, mutating := mutates(op.ID)
		if says := sentences[id]; (says == "") != (op.Class == read || op.Class == growth.Never || mutating || rule == "mutate" || rule == "recommendation") {
			t.Errorf("an administrator reads %q of %s", says, op.ID)
		}
	}
	for _, of := range []string{"campaign", "campaign_budget", "ad_group_ad", "ad_group_criterion", "campaign_criterion", "asset_group", "shared_set", "customer_negative_criterion", "book_campaigns"} {
		if _, known := kinds()[of]; !known {
			t.Errorf("a mutate with a %s in it is refused", of)
		}
	}
	for _, named := range []map[string]string{joins, prefixed(why), prefixed(sentences)} {
		for id := range named {
			if !seen[id] {
				t.Errorf("there is no method %s", id)
			}
		}
	}
	for _, id := range final {
		if !seen[prefix+id] {
			t.Errorf("there is no method %s", id)
		}
	}
	for collection, kind := range map[string]string{"campaignBudgets": "campaign_budget", "adGroupCriteria": "ad_group_criterion", "biddingStrategies": "bidding_strategy",
		"customerUserAccesses": "customer_user_access", "AdGroupCriterionCustomizers": "ad_group_criterion_customizer"} {
		if got := singular(collection); got != kind {
			t.Errorf("%s is %s", collection, got)
		}
	}
}

func prefixed(of map[string]string) map[string]string {
	out := map[string]string{}
	for id, s := range of {
		out[prefix+id] = s
	}
	return out
}
