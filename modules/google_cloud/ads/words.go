package ads

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// wording puts mutations into the words that an administrator reads.
type wording struct {
	live     live
	currency string
}

// called are the kinds whose own name says little. Any other is its name with spaces.
var called = map[string]string{
	"ad_group_ad": "ad", "ad_group_criterion": "ad group target", "campaign_criterion": "campaign target",
	"asset_group_listing_group_filter": "listing group", "campaign_budget": "budget", "customer": "ad account",
	"shared_criterion": "shared list entry", "customer_user_access": "access", "customer_user_access_invitation": "invitation",
}

func kindWords(kind string) string {
	if s := called[kind]; s != "" {
		return s
	}
	return strings.ReplaceAll(kind, "_", " ")
}

// kind is what a mutation is of. A target that is a keyword is called one.
func (w wording) kind(m mutation) string {
	if lookup(m.object, "keyword.text") != nil || lookup(w.live[m.name], "keyword.text") != nil {
		if truthy(m.object["negative"]) || truthy(w.live[m.name]["negative"]) {
			return "negative keyword"
		}
		return "keyword"
	}
	return kindWords(m.of)
}

// title is what a thing calls itself, as it is now and else as a change makes it.
func (w wording) title(m mutation) string {
	for _, of := range []map[string]any{w.live[m.name], m.object} {
		for _, field := range []string{"name", "keyword.text", "descriptive_name", "email_address"} {
			if s := str(lookup(of, field)); s != "" {
				return growth.Line(s, 80)
			}
		}
	}
	return ""
}

// about is which one a mutation is of. What has no name is called by its resource.
func (w wording) about(m mutation) string {
	kind, title := w.kind(m), w.title(m)
	switch {
	case title != "":
		return capital(kind) + " " + title
	case m.name != "":
		return capital(kind) + " " + m.name
	}
	return capital(kind)
}

// named is a resource by its kind and its name.
func (w wording) named(name string) string {
	_, kind, _ := kindOf(name)
	return w.about(mutation{of: kind, name: name})
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// does is what a mutation does, in one or two words.
func (w wording) does(m mutation) string {
	if m.deed == update && len(m.mask) == 1 && m.mask[0] == "status" {
		switch m.object["status"] {
		case "PAUSED":
			return "pause"
		case "ENABLED":
			return "turn on"
		}
	}
	return map[deed]string{create: "create", update: "change", remove: "remove"}[m.deed]
}

// sentences are of the methods that no mutation says.
var sentences = map[string]string{
	"customers.accountLinks.create":                                   "link an account of another company's to the ad account",
	"customers.adGroupAds.removeAutomaticallyCreatedAssets":           "take texts and images that Google made out of an ad",
	"customers.removeCampaignAutomaticallyCreatedAsset":               "take texts and images that Google made out of a campaign",
	"customers.batchJobs.run":                                         "make all the changes of a batch job",
	"customers.campaignDrafts.promote":                                "put the changes of a draft into its campaign",
	"customers.campaigns.enablePMaxBrandGuidelines":                   "turn on brand guidelines for campaigns",
	"customers.createCustomerClient":                                  "create an ad account below this manager account",
	"customers.customerManagerLinks.moveManagerLink":                  "move the ad account to another manager account",
	"customers.dataLinks.create":                                      "link data of another product to the ad account",
	"customers.dataLinks.remove":                                      "remove a link to data of another product",
	"customers.dataLinks.update":                                      "change a link to data of another product",
	"customers.experiments.endExperiment":                             "end an experiment",
	"customers.experiments.graduateExperiment":                        "turn an experiment into campaigns of their own",
	"customers.experiments.promoteExperiment":                         "put the changes of an experiment into its campaign",
	"customers.experiments.scheduleExperiment":                        "start an experiment",
	"customers.incentives.applyIncentive":                             "take an offer of Google's for the ad account",
	"customers.localServices.appendLeadConversation":                  "send messages to people who asked for a service",
	"customers.localServicesLeads.provideLeadFeedback":                "tell Google what became of a lead",
	"customers.multiPartyAuthReview.resolve":                          "answer a review of somebody else's change",
	"customers.offlineUserDataJobs.addOperations":                     "add customers' data to a job",
	"customers.offlineUserDataJobs.create":                            "create a job for customers' data",
	"customers.offlineUserDataJobs.run":                               "have Google take customers' data from a job",
	"customers.operations.cancel":                                     "cancel an operation that Google still works on",
	"customers.operations.delete":                                     "delete an operation of Google's",
	"customers.productLinkInvitations.create":                         "invite another product's account to a link",
	"customers.productLinkInvitations.remove":                         "remove an invitation to a link",
	"customers.productLinkInvitations.update":                         "answer an invitation to a link",
	"customers.productLinks.create":                                   "link an account of another product to the ad account",
	"customers.productLinks.remove":                                   "remove a link to an account of another product",
	"customers.recommendations.dismiss":                               "dismiss recommendations",
	"customers.reservations.bookCampaigns":                            "book campaigns at the price of a quote",
	"customers.smartCampaignSettings.generatePMaxDraftCampaign":       "make a draft of a Performance Max campaign",
	"customers.startIdentityVerification":                             "start Google's check of who your company is",
	"customers.thirdPartyAppAnalyticsLinks.regenerateShareableLinkId": "make a new ID for the link to an app analytics company",
	"customers.uploadCallConversions":                                 "upload what came of calls",
	"customers.uploadClickConversions":                                "upload what came of clicks",
	"customers.uploadConversionAdjustments":                           "correct conversions that were counted",
	"customers.uploadUserData":                                        "give Google data about customers",
	"customers.youTubeVideoUploads.remove":                            "remove videos from YouTube",
	"customers.youTubeVideoUploads.update":                            "change who can see videos on YouTube",
}

// says is what a call does, as the middle of the question that an administrator reads.
func (w wording) says(call *growth.Call, all []mutation) string {
	if ruleOf(call.Op.ID) == "recommendation" {
		return fmt.Sprintf("apply %s of Google's", count(len(recommendations(call.Body)), "recommendation"))
	}
	if len(all) == 0 {
		return sentences[strings.TrimPrefix(call.Op.ID, prefix)]
	}
	later := pick(strings.HasSuffix(call.Op.ID, ".addOperations"), "add to a batch job: ", "")
	first := all[0]
	if len(all) == 1 {
		title := w.title(first)
		kind := w.kind(first)
		if title == "" {
			return later + w.does(first) + " " + article(kind)
		}
		return later + w.does(first) + " the " + kind + " " + title
	}
	does, kind := w.does(first), w.kind(first)
	for _, m := range all[1:] {
		if w.does(m) != does {
			does = "change"
		}
		if w.kind(m) != kind {
			kind = ""
		}
	}
	if kind == "" {
		return fmt.Sprintf("%smake %s in the ad account", later, count(len(all), "change"))
	}
	return later + does + " " + count(len(all), kind)
}

func count(n int, of string) string {
	if n == 1 {
		return "1 " + of
	}
	if rest, is := strings.CutSuffix(of, "y"); is && of != "key" && !strings.HasSuffix(of, "ay") {
		return fmt.Sprintf("%d %sies", n, rest)
	}
	return fmt.Sprintf("%d %ss", n, of)
}

func article(of string) string {
	if strings.ContainsRune("aeiou", rune(of[0])) {
		return "an " + of
	}
	return "a " + of
}

// changes are what an administrator reads of these: each by itself, and where they are more than
// there is room for, those from the tenth on together. more is how many fields are left out.
func (w wording) changes(all []mutation) (out []module.PlanChange, more int) {
	alone := all
	if len(all) > mostShown {
		alone = all[:mostShown-1]
	}
	for _, m := range alone {
		one, left := w.change(m)
		out, more = append(out, one), more+left
	}
	if len(alone) == len(all) {
		return out, more
	}
	rest := all[len(alone):min(len(all), mostAsked)]
	last := module.PlanChange{About: fmt.Sprintf("%d more", len(all)-len(alone))}
	for i, m := range rest {
		one, left := w.change(m)
		more += left
		after := []string{one.To}
		for _, f := range one.Fields {
			after = append(after, f.Label+": "+f.After)
		}
		if one.Text != "" {
			after = append(after, one.Text)
		}
		last.Fields = append(last.Fields, module.PlanField{Name: fmt.Sprintf("change_%d", len(alone)+i+1), Label: growth.Line(one.About, 80), After: strings.Join(after, "; ")})
	}
	return append(out, last), more
}

// change is one mutation as an administrator reads it, and how many of its fields are left out.
func (w wording) change(m mutation) (out module.PlanChange, more int) {
	out = module.PlanChange{About: w.about(m), To: w.does(m)}
	is := w.live[m.name]
	if m.deed == remove {
		return out, 0
	}
	paths := m.mask
	if m.deed == create {
		paths = leaves(m.object, "")
	}
	var fields []growth.Change
	var text []string
	for _, path := range paths {
		now := lookup(m.object, path)
		if said := adWords(path, now); len(said) > 0 {
			text = append(text, said...)
			if was := adWords(path, lookup(is, path)); len(was) > 0 {
				fields = append(fields, growth.Change{Path: path, Was: strings.Join(was, "\n")})
			}
			continue
		}
		fields = append(fields, growth.Change{Path: path, Was: w.value(path, lookup(is, path)), Now: w.value(path, now)})
	}
	if m.exempt {
		fields = append(fields, growth.Change{Path: "policy_exemption", Now: "asks Google to show what its policies flagged"})
	}
	out.Fields, more = growth.Fields(fields)
	out.Text = strings.Join(text, "\n")
	return out, more
}

// value is one of Google's as a person reads it: micros as an amount in the ad account's currency.
func (w wording) value(path string, v any) any {
	if !strings.HasSuffix(path, "_micros") {
		return v
	}
	n, is := number(v)
	if !is {
		return v
	}
	amount := new(big.Rat).Quo(n, million)
	digits := 2
	for _, more := range []int{3, 4, 5, 6} {
		if back, ok := new(big.Rat).SetString(amount.FloatString(digits)); ok && back.Cmp(amount) == 0 {
			break
		}
		digits = more
	}
	return strings.TrimSpace(amount.FloatString(digits) + " " + w.currency)
}

// adWords are the lines of a value that customers read: the texts of headlines, descriptions and
// the like, and where a click leads. It is empty for any other value.
func adWords(path string, v any) []string {
	last := path[strings.LastIndexByte(path, '.')+1:]
	if last == "text" && !strings.HasPrefix(path, "keyword") {
		if s := str(v); s != "" {
			return []string{s}
		}
	}
	var out []string
	for _, one := range list(v) {
		s := str(object(one)["text"])
		if last == "final_urls" || last == "final_mobile_urls" {
			s = str(one)
		}
		if s == "" {
			return nil // a list of something else
		}
		out = append(out, label(last)+": "+s)
	}
	return out
}

// label is what an entry of a list is: headlines is Headline.
func label(of string) string {
	return capital(strings.ReplaceAll(strings.TrimSuffix(of, "s"), "_", " "))
}
