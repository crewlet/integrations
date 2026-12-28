package ads

import (
	"math/big"
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// trackingFields are what a click's URL carries, which no customer reads.
var trackingFields = []string{"tracking_url_template", "final_url_suffix", "url_custom_parameters"}

// biddingSchemes are the ways to bid of which a campaign or a portfolio has one. Another one is
// spend.
var biddingSchemes = []string{"bidding_strategy", "commission", "manual_cpa", "manual_cpc", "manual_cpm",
	"manual_cpv", "maximize_conversions", "maximize_conversion_value", "target_cpa", "target_cpc",
	"target_cpm", "target_cpv", "fixed_cpm", "target_impression_share", "target_roas", "target_spend",
	"percent_cpc", "enhanced_cpc"}

// biddingRules are the fields within one scheme. A higher target, floor or ceiling, a cap that goes
// and a lower target ROAS bid more. A ceiling, the target CPA of maximize conversions and a target
// ROAS narrow where none was, and any other value there is spend.
func biddingRules(prefix string) []rule {
	out := raises(prefix+"target_cpa.target_cpa_micros", prefix+"target_cpc.target_cpc_micros",
		prefix+"target_spend.target_spend_micros", prefix+"target_cpa.cpc_bid_floor_micros",
		prefix+"target_roas.cpc_bid_floor_micros", prefix+"commission.commission_rate_micros",
		prefix+"target_impression_share.location_fraction_micros", prefix+"target_roas_tolerance_percent_millis")
	out = append(out, limits(raise, prefix+"target_spend.cpc_bid_ceiling_micros",
		prefix+"target_cpa.cpc_bid_ceiling_micros", prefix+"target_roas.cpc_bid_ceiling_micros",
		prefix+"target_impression_share.cpc_bid_ceiling_micros", prefix+"maximize_conversions.target_cpa_micros")...)
	out = append(out, limits(lower, prefix+"target_roas.target_roas", prefix+"maximize_conversion_value.target_roas")...)
	out = append(out, rule{path: prefix + "target_impression_share.location", how: toward, hi: spend, lo: operate,
		lows: []string{"ANYWHERE_ON_PAGE"}})
	return append(out, turnsOn(prefix+"manual_cpc.enhanced_cpc_enabled")...)
}

// schemeSwitched is spend where an update sets another bidding scheme than the one that runs, or
// nobody knows which that is: another strategy bids by other rules. A campaign on a portfolio
// strategy runs none of its own, whatever its type says, so any scheme is another then.
func schemeSwitched(typeField string) func(mutation, live) growth.Class {
	return func(m mutation, l live) growth.Class {
		running := strings.ToLower(str(l[m.name][typeField]))
		portfolio := str(l[m.name]["bidding_strategy"]) != ""
		for _, path := range m.mask {
			scheme, _, _ := strings.Cut(path, ".")
			if slices.Contains(biddingSchemes, scheme) && (running == "" || scheme != running || portfolio) {
				return spend
			}
		}
		return read
	}
}

func campaignFamily() family {
	switched := schemeSwitched("bidding_strategy_type")
	f := family{create: made(spend), remove: fixed(admin), other: admin,
		update: func(m mutation, l live) growth.Class {
			return max(switched(m, l), budgetRepointed(m, l), windowMoved(m, l))
		}}
	f.fields = append(f.fields, statusRule(spend),
		rule{path: "campaign_budget", how: always, hi: read},  // budgetRepointed judges it
		rule{path: "bidding_strategy", how: always, hi: read}, // schemeSwitched does
		rule{path: "geo_target_type_setting.positive_geo_target_type", how: toward, hi: spend, lo: operate,
			lows: []string{"PRESENCE"}},
		rule{path: "geo_target_type_setting.negative_geo_target_type", how: toward, hi: spend, lo: operate,
			lows: []string{"PRESENCE_OR_INTEREST"}},
		// BROAD is the one value Google offers, so no value set lowers.
		rule{path: "keyword_match_type", how: always, hi: spend},
		rule{path: "start_date_time", how: earlier, hi: spend, lo: operate},
		rule{path: "end_date_time", how: later, hi: spend, lo: operate},
		rule{path: "frequency_caps", how: grows, hi: spend, lo: operate},
		rule{path: "targeting_setting", how: always, hi: spend},
		rule{path: "dynamic_search_ads_setting.use_supplied_urls_only", how: off, hi: spend, lo: operate},
		rule{path: "asset_automation_settings", how: optsIn, hi: public, lo: operate},
	)
	f.fields = append(f.fields, biddingRules("")...)
	f.fields = append(f.fields, turnsOn("network_settings.target_google_search", "network_settings.target_search_network",
		"network_settings.target_content_network", "network_settings.target_partner_search_network",
		"network_settings.target_youtube", "network_settings.target_google_tv_network",
		"ai_max_setting.enable_ai_max", "shopping_setting.enable_local",
		"shopping_setting.ignore_brand_exclusion_in_shopping_ads", "real_time_bidding_setting.opt_in")...)
	f.fields = append(f.fields, raises("shopping_setting.campaign_priority")...)
	// A channel or inventory added, or a category bid raised: what was added
	// is not told from what was narrowed without reading every list, so spend.
	f.fields = append(f.fields, classed(spend, "demand_gen_campaign_settings", "video_campaign_settings",
		"pmax_campaign_settings", "travel_campaign_settings", "hotel_setting", "app_campaign_setting",
		"local_campaign_setting", "local_services_campaign_settings", "payment_mode")...)
	f.fields = append(f.fields, classed(public, "brand_guidelines", "text_guidelines", "vanity_pharma",
		"excluded_parent_asset_field_types", "excluded_parent_asset_set_types")...)
	f.fields = append(f.fields, classed(admin, "contains_eu_political_advertising",
		"third_party_integration_partners")...)
	f.fields = append(f.fields, operates(append([]string{"name", "campaign_group", "ad_serving_optimization_status",
		"optimization_goal_setting", "selective_optimization", "view_through_conversion_optimization_enabled"},
		trackingFields...)...)...)
	return f
}

// budgetRepointed is a campaign that gets another budget. It operates only where the new one adds no
// more to a day, at the most, than the daily budget that it leaves and that no other campaign keeps.
// It is spend where either was not read, or where the one it leaves is a total: what is left of that
// changes with every click, so a plan could not be compared with it.
func budgetRepointed(m mutation, l live) growth.Class {
	if !slices.Contains(m.mask, "campaign_budget") {
		return read
	}
	from, to := l[str(l[m.name]["campaign_budget"])], l[str(m.object["campaign_budget"])]
	if from == nil || to == nil || !soleUse(from) || totalBudget(from) {
		return spend
	}
	most := pick(totalBudget(to), to["total_amount_micros"], to["amount_micros"])
	return rule{how: raise, hi: spend, lo: operate}.classOf(from["amount_micros"], most, false)
}

// windowMoved is a campaign that starts or ends at another time. A SHORTER TIME PUTS A TOTAL BUDGET
// INTO FEWER DAYS, so whether it narrows is for the fields' own rules only where the budget was
// read and is one for each day.
func windowMoved(m mutation, l live) growth.Class {
	if !slices.ContainsFunc(window, func(field string) bool { return slices.Contains(m.mask, field) }) {
		return read
	}
	of := l[str(l[m.name]["campaign_budget"])]
	return pick(of == nil || totalBudget(of), spend, read)
}

// window are the fields of a campaign that say when it runs.
var window = []string{"start_date_time", "end_date_time"}

// soleUse reports whether a budget as read is one campaign's alone.
func soleUse(budget map[string]any) bool {
	n, ok := number(budget["reference_count"])
	return ok && n.Cmp(big.NewRat(1, 1)) == 0
}

// totalBudget reports whether a budget as read is a total, or may be one.
func totalBudget(budget map[string]any) bool {
	v, set := budget["total_amount_micros"]
	n, ok := number(v)
	return set && (!ok || n.Sign() != 0)
}

func adGroupFamily() family {
	f := family{create: made(spend), remove: fixed(admin), other: admin}
	f.fields = append(f.fields, statusRule(spend))
	f.fields = append(f.fields, raises("cpc_bid_micros", "cpm_bid_micros", "cpv_bid_micros", "target_cpa_micros",
		"target_cpm_micros", "percent_cpc_bid_micros", "fixed_cpm_micros", "target_cpv_micros", "target_cpc_micros")...)
	f.fields = append(f.fields, compared(lower, "target_roas")...)
	f.fields = append(f.fields, turnsOn("optimized_targeting_enabled", "vertical_ads_format_setting.enable_booking_links",
		"vertical_ads_format_setting.enable_vertical_promotion_ads")...)
	f.fields = append(f.fields, compared(off, "exclude_demographic_expansion",
		"ai_max_ad_group_setting.disable_search_term_matching", "vertical_ads_format_setting.disable_text_ads")...)
	f.fields = append(f.fields, classed(spend, "targeting_setting", "demand_gen_ad_group_settings")...)
	f.fields = append(f.fields, classed(public, "excluded_parent_asset_field_types", "excluded_parent_asset_set_types")...)
	f.fields = append(f.fields, operates(append([]string{"name", "ad_rotation_mode", "display_custom_bid_dimension",
		"video_ad_group_settings"}, trackingFields...)...)...)
	return f
}

// negative reports whether a criterion excludes: what a create sets, else
// what it is live, since Google keeps a criterion's negative as it was made
// and ignores one an update sends; ok is false where nobody knows.
func negative(m mutation, l live) (neg, ok bool) {
	if m.deed == create {
		return truthy(m.object["negative"]), true
	}
	if s := l[m.name]; s != nil {
		return truthy(s["negative"]), true
	}
	return false, false
}

// criterionStatus is a criterion's status set: an exclusion enabled narrows,
// paused widens; a targeting criterion the other way round. Only the status
// that narrows, by its name, lowers: a number may be either.
func criterionStatus(m mutation, l live) growth.Class {
	if !slices.Contains(m.mask, "status") {
		return read
	}
	neg, ok := negative(m, l)
	status := str(m.object["status"])
	return pick(ok && status == pick(neg, "ENABLED", "PAUSED"), operate, spend)
}

func adGroupCriterionFamily() family {
	f := family{other: admin, update: criterionStatus}
	f.create = func(m mutation, _ live) growth.Class {
		if lg, ok := m.object["listing_group"].(map[string]any); ok {
			return pick(str(lg["type"]) == "UNIT" && truthy(m.object["negative"]), operate, spend)
		}
		// A negative excludes; a positive keyword or targeting criterion widens
		// unless it only observes, which the request does not say.
		return pick(truthy(m.object["negative"]), operate, spend)
	}
	f.remove = func(m mutation, l live) growth.Class {
		neg, ok := negative(m, l)
		return pick(ok && neg, spend, admin)
	}
	f.fields = append(f.fields, raises("cpc_bid_micros", "cpm_bid_micros", "cpv_bid_micros", "percent_cpc_bid_micros",
		"bid_modifier")...)
	f.fields = append(f.fields, classed(public, "final_urls", "final_mobile_urls")...)
	f.fields = append(f.fields, operates(trackingFields...)...)
	f.fields = append(f.fields, rule{path: "status", how: always, hi: read}) // criterionStatus judges it
	return f
}

// widensWhenRemoved are the campaign criterion types whose removal can widen
// targeting to everything: the last one of its dimension gone.
var widensWhenRemoved = []string{"LOCATION", "PROXIMITY", "LOCATION_GROUP", "LANGUAGE", "AD_SCHEDULE", "AUDIENCE",
	"LISTING_SCOPE", "BRAND_LIST"}

func campaignCriterionFamily() family {
	f := family{other: admin, update: criterionStatus}
	f.create = func(m mutation, _ live) growth.Class {
		if truthy(m.object["negative"]) {
			return operate
		}
		if deviceModifier(m.object) {
			return pick(above(m.object["bid_modifier"], 1), spend, operate)
		}
		return spend // anything it targets widens: a country, a second criterion of a dimension
	}
	f.remove = func(m mutation, l live) growth.Class {
		s := l[m.name]
		switch {
		case s == nil:
			return admin
		case truthy(s["negative"]), slices.Contains(widensWhenRemoved, str(s["type"])):
			return spend
		}
		return admin
	}
	f.fields = append(f.fields, raises("bid_modifier")...)
	f.fields = append(f.fields, rule{path: "status", how: always, hi: read})
	return f
}

// deviceModifier reports whether a campaign criterion made is a device's bid
// modifier alone, which targets nothing every campaign does not: a device and
// its modifier, and nothing else but its campaign.
func deviceModifier(m map[string]any) bool {
	for k := range m {
		if !slices.Contains([]string{"campaign", "device", "bid_modifier", "resource_name"}, k) {
			return false
		}
	}
	return m["device"] != nil && m["bid_modifier"] != nil
}

// above reports whether a number is above x; unreadable is above, the
// higher class.
func above(v any, x float64) bool {
	n, ok := number(v)
	if !ok {
		return true
	}
	f, _ := n.Float64()
	return f > x
}

func budgetFamily() family {
	f := family{create: fixed(operate), remove: fixed(admin), other: admin}
	f.fields = append(f.fields, raises("amount_micros", "total_amount_micros")...)
	f.fields = append(f.fields, rule{path: "delivery_method", how: toward, hi: spend, lo: operate,
		lows: []string{"STANDARD"}})
	f.fields = append(f.fields, classed(spend, "budget_network_settings")...)
	f.fields = append(f.fields, operates("name", "explicitly_shared", "aligned_bidding_strategy_id")...)
	return f
}

func biddingStrategyFamily() family {
	f := family{create: fixed(operate), remove: fixed(admin), other: admin, update: schemeSwitched("type")}
	f.fields = append(f.fields, biddingRules("")...)
	f.fields = append(f.fields, operates("name", "aligned_campaign_budget_id", "currency_code")...)
	return f
}

// bidModifierFamily: a modifier above 1.0 bids more, and
// removing one below 1.0 raises bids to 1.0x.
func bidModifierFamily() family {
	return family{
		create: func(m mutation, _ live) growth.Class {
			return pick(above(m.object["bid_modifier"], 1), spend, operate)
		},
		remove: func(m mutation, l live) growth.Class {
			s := l[m.name]
			return pick(s == nil || !above(s["bid_modifier"], 0.999999), spend, operate)
		},
		fields: raises("bid_modifier"), other: spend,
	}
}

func seasonalityFamily() family {
	return family{
		create: func(m mutation, _ live) growth.Class {
			return pick(above(m.object["conversion_rate_modifier"], 1), spend, operate)
		},
		remove: func(m mutation, l live) growth.Class {
			s := l[m.name]
			return pick(s != nil && !above(s["conversion_rate_modifier"], 0.999999), spend, admin)
		},
		fields: append(raises("conversion_rate_modifier"), operates("name", "description")...),
		// A longer window or more campaigns or channels in scope bids up more.
		other: spend,
	}
}

// adGroupAdFamily: enabling an ad spends and publishes its
// text, spend being the higher; removing one retracts what was published.
func adGroupAdFamily() family {
	f := family{create: made(spend), remove: fixed(public), other: public}
	f.fields = append(f.fields, statusRule(spend),
		rule{path: "start_date_time", how: earlier, hi: spend, lo: operate},
		rule{path: "end_date_time", how: later, hi: spend, lo: operate},
		rule{path: "ad_group_ad_asset_automation_settings", how: optsIn, hi: public, lo: operate})
	f.fields = append(f.fields, classed(public, "policy_validation_parameter", "ad")...)
	return f
}

// adFamily has updates alone: an ad's content is what customers read.
func adFamily() family {
	f := family{create: fixed(public), remove: fixed(public), other: public}
	f.fields = append(f.fields, operates(append([]string{"name"}, trackingFields...)...)...)
	return f
}

// assetFamily: an asset made is shown by nothing until linked; one
// changed may be showing already, which nobody can tell, so public.
func assetFamily() family {
	return family{create: fixed(operate), remove: fixed(admin), other: public,
		fields: operates(append([]string{"name"}, trackingFields...)...)}
}

// assetLinkFamily: a link enabled starts showing its asset.
func assetLinkFamily() family {
	return family{create: made(public), remove: fixed(public), other: public,
		fields: []rule{statusRule(public)}}
}

func assetGroupFamily() family {
	f := family{create: made(spend), remove: fixed(admin), other: admin}
	f.fields = append(f.fields, statusRule(spend))
	f.fields = append(f.fields, classed(public, "final_urls", "final_mobile_urls", "path1", "path2",
		"google_local_services_info")...)
	f.fields = append(f.fields, operates(append([]string{"name"}, trackingFields...)...)...)
	return f
}

func assetGroupSignalFamily() family {
	return family{
		create: func(m mutation, _ live) growth.Class {
			switch {
			case m.exempt:
				return public
			case m.object["search_theme"] != nil, m.object["local_services_id"] != nil:
				return spend
			}
			return operate
		},
		remove: fixed(operate), other: spend,
	}
}

// listingIncluded reports whether a listing group brings products in.
func listingIncluded(m map[string]any) bool { return str(m["type"]) != "UNIT_EXCLUDED" }

func listingGroupFamily() family {
	return family{
		create: func(m mutation, _ live) growth.Class { return pick(listingIncluded(m.object), spend, operate) },
		remove: func(m mutation, l live) growth.Class {
			s := l[m.name]
			return pick(s == nil || !listingIncluded(s), spend, operate)
		},
		update: func(m mutation, _ live) growth.Class { return pick(listingIncluded(m.object), spend, operate) },
		other:  operate,
	}
}

// pageFeed reports whether an asset set link or member is a page feed's, read
// off the asset set as it is now; ok is false where nobody knows.
func pageFeed(m mutation, l live) (feed, ok bool) {
	for _, key := range []string{"asset_set"} {
		if name := str(m.object[key]); name != "" {
			if s := l[name]; s != nil {
				return str(s["type"]) == "PAGE_FEED", true
			}
		}
	}
	if s := l[m.name]; s != nil {
		if set, ok := s["asset_set_type"]; ok {
			return str(set) == "PAGE_FEED", true
		}
	}
	return false, false
}

// assetSetLinkFamily is of the links of an asset set and of its members: a page feed
// widens where its URLs serve, every other set shows its items.
func assetSetLinkFamily() family {
	return family{
		create: func(m mutation, l live) growth.Class {
			feed, ok := pageFeed(m, l)
			return pick(!ok || feed, spend, public)
		},
		remove: func(m mutation, l live) growth.Class {
			feed, ok := pageFeed(m, l)
			return pick(ok && feed, operate, public)
		},
		other: public,
	}
}

// restrictionFamily is a list that narrows reach: adding narrows (operate),
// removing widens (spend).
func restrictionFamily() family {
	return family{create: fixed(operate), remove: fixed(spend), other: operate}
}

// negativeListFamily: a brand in an inclusion list works
// the other way, so a brand entry is spend both ways.
func negativeListFamily() family {
	return family{
		create: func(m mutation, _ live) growth.Class { return pick(m.object["brand"] != nil, spend, operate) },
		remove: fixed(spend), other: operate,
	}
}

// entityFamily: configuration made and changed is operate, and
// removed for good is admin.
func entityFamily() family {
	return family{create: fixed(operate), remove: fixed(admin), other: operate}
}

// goalFamily: a higher value makes value bidding bid more.
func goalFamily() family {
	valued := func(m map[string]any) bool {
		for _, key := range []string{"value_multiplier", "additional_value", "high_lifetime_value_multiplier",
			"additional_high_lifetime_value", "target_option", "enable_bid_adjustments_for_loyalty_members"} {
			if containsKey(m, key) {
				return true
			}
		}
		return false
	}
	f := family{remove: fixed(operate), other: spend}
	f.create = func(m mutation, _ live) growth.Class {
		switch {
		case valued(m.object):
			return spend
		case containsKey(m.object, "show_targeted_loyalty_member_benefits_in_pla"):
			return public
		}
		return operate
	}
	for _, scope := range []string{"new_customer_acquisition_goal_settings", "retention_goal_settings",
		"loyalty_retention_goal_settings", "value_settings_override"} {
		f.fields = append(f.fields, raises(scope+".value_multiplier", scope+".additional_value",
			scope+".high_lifetime_value_multiplier", scope+".additional_high_lifetime_value")...)
	}
	f.fields = append(f.fields, turnsOn("enable_bid_adjustments_for_loyalty_members")...)
	f.fields = append(f.fields, rule{path: "show_targeted_loyalty_member_benefits_in_pla", how: on, hi: public,
		lo: operate})
	return f
}

// valueRuleFamily is of conversion value rules and their sets: as with a
// goal, what makes a conversion worth more makes value bidding bid
// more, so a rule made or enabled, or a value raised, is spend; one paused or
// a value lowered operates, and one removed for good is admin.
func valueRuleFamily() family {
	f := family{create: made(spend), remove: fixed(admin), other: spend}
	f.fields = append(f.fields, statusRule(spend))
	f.fields = append(f.fields, raises("action.value")...)
	return f
}

// conversionActionFamily: configuration, as
// entityFamily, but what a conversion is worth (value_settings) is a goal's
// kind of change, so a default value raised, or any other value setting, is
// spend.
func conversionActionFamily() family {
	f := family{remove: fixed(admin), other: operate}
	f.create = func(m mutation, _ live) growth.Class { return pick(m.object["value_settings"] != nil, spend, operate) }
	f.fields = append(f.fields, classed(spend, "value_settings")...)
	f.fields = append(f.fields, raises("value_settings.default_value")...)
	return f
}

// containsKey reports whether key is set anywhere in m.
func containsKey(m map[string]any, key string) bool {
	for k, v := range m {
		if k == key {
			return true
		}
		if inner, ok := v.(map[string]any); ok && containsKey(inner, key) {
			return true
		}
	}
	return false
}

// customerFamily has updates alone: an account is made and ended by other means.
func customerFamily() family {
	f := family{create: fixed(admin), remove: fixed(admin), other: admin}
	f.fields = append(f.fields, operates("descriptive_name", "tracking_url_template", "final_url_suffix",
		"auto_tagging_enabled", "call_reporting_setting")...)
	f.fields = append(f.fields, rule{path: "video_brand_safety_suitability", how: toward, hi: spend, lo: operate,
		lows: []string{"LIMITED_INVENTORY"}})
	f.fields = append(f.fields, classed(admin, "local_services_settings.redemption_provider_info",
		"video_customer.third_party_integration_partners")...)
	return f
}

// accountBudgetFamily: a proposal creates, raises or
// extends a spending limit (spend), lowers or shortens it (operate), or ends
// or removes one (admin).
func accountBudgetFamily() family {
	return family{
		create: func(m mutation, l live) growth.Class {
			switch str(m.object["proposal_type"]) {
			case "CREATE":
				return spend
			case "END", "REMOVE":
				return admin
			case "UPDATE":
				current := l[str(m.object["account_budget"])]
				if current == nil || str(m.object["proposed_spending_limit_type"]) == "INFINITE" ||
					str(m.object["proposed_end_time_type"]) == "FOREVER" {
					return spend
				}
				limit := rule{how: raise, hi: spend, lo: operate}.classOf(
					current["approved_spending_limit_micros"], m.object["proposed_spending_limit_micros"], false)
				end := rule{how: later, hi: spend, lo: operate}.classOf(
					current["approved_end_date_time"], m.object["proposed_end_date_time"], false)
				start := pick(m.object["proposed_start_date_time"] != nil, spend, operate)
				return max(max(limit, end), start)
			}
			return admin
		},
		remove: fixed(admin), other: admin,
	}
}

// subscriptionFamily: an enabled subscription lets
// Google make its type's changes unasked, so it is that type's class; only
// PAUSED by its name lowers. An update's type is its name's last segment,
// since Google keeps the type it was made with.
func subscriptionFamily() family {
	byStatus := func(m mutation, _ live) growth.Class {
		if str(m.object["status"]) == "PAUSED" {
			return operate
		}
		kind := str(m.object["type"])
		if m.deed == update {
			kind = m.name[strings.LastIndex(m.name, "/")+1:]
		}
		return subscribed(kind)
	}
	return family{create: byStatus, update: byStatus, remove: fixed(operate), other: admin,
		fields: []rule{{path: "status", how: always, hi: read}}} // byStatus judges it
}

// subscribed is the class of letting Google apply a recommendation type's
// changes unasked: the type's own, but admin for a spend type that may set a
// budget, since Google picks the amount as it applies and no limit holds it.
func subscribed(kind string) growth.Class {
	c := recommendationClass(kind)
	return pick(c == spend && !slices.Contains(unbudgetedRecommendations, kind), admin, c)
}

// recommendationClass is a recommendation type's class; a
// type the table does not name is spend, which applied or subscribed is held
// to what it sets of a budget (applied, subscribed).
func recommendationClass(kind string) growth.Class {
	switch {
	case slices.Contains(publicRecommendations, kind):
		return public
	case slices.Contains(operateRecommendations, kind):
		return operate
	}
	return spend
}

// The recommendation types that publish or only operate; every other is spend.
var (
	publicRecommendations = []string{"TEXT_AD", "RESPONSIVE_SEARCH_AD", "RESPONSIVE_SEARCH_AD_ASSET",
		"RESPONSIVE_SEARCH_AD_IMPROVE_AD_STRENGTH", "IMPROVE_PERFORMANCE_MAX_AD_STRENGTH",
		"IMPROVE_DEMAND_GEN_AD_STRENGTH", "CALLOUT_ASSET", "SITELINK_ASSET", "CALL_ASSET", "LEAD_FORM_ASSET",
		"DYNAMIC_IMAGE_EXTENSION_OPT_IN"}
	operateRecommendations = []string{"OPTIMIZE_AD_ROTATION", "CAMPAIGN_SPECIFIC_APP_GOAL",
		"REFRESH_CUSTOMER_MATCH_LIST", "IMPROVE_GOOGLE_TAG_COVERAGE", "SHOPPING_ADD_AGE_GROUP", "SHOPPING_ADD_COLOR",
		"SHOPPING_ADD_GENDER", "SHOPPING_ADD_GTIN", "SHOPPING_ADD_MORE_IDENTIFIERS", "SHOPPING_ADD_SIZE",
		"SHOPPING_FIX_DISAPPROVED_PRODUCTS", "SHOPPING_FIX_SUSPENDED_MERCHANT_CENTER_ACCOUNT",
		"SHOPPING_FIX_MERCHANT_CENTER_ACCOUNT_SUSPENSION_WARNING"}
	// unbudgetedRecommendations are the ones that spend and set no budget: they add keywords,
	// raise bids or targets, or widen networks, and the budgets hold what a day may cost. Any
	// other that spends may set one.
	unbudgetedRecommendations = []string{"KEYWORD", "KEYWORD_MATCH_TYPE", "ENHANCED_CPC_OPT_IN",
		"SEARCH_PARTNERS_OPT_IN", "DISPLAY_EXPANSION_OPT_IN", "RAISE_TARGET_CPA_BID_TOO_LOW", "RAISE_TARGET_CPA",
		"LOWER_TARGET_ROAS"}
)

// families is every rule family by its matrix name.
func families() map[string]family {
	return map[string]family{
		"campaign": campaignFamily(), "ad_group": adGroupFamily(),
		"ad_group_criterion": adGroupCriterionFamily(), "campaign_criterion": campaignCriterionFamily(),
		"budget": budgetFamily(), "bidding_strategy": biddingStrategyFamily(),
		"bid_modifier": bidModifierFamily(), "seasonality": seasonalityFamily(),
		"ad_group_ad": adGroupAdFamily(), "ad": adFamily(), "asset": assetFamily(),
		"asset_link": assetLinkFamily(), "asset_group": assetGroupFamily(),
		"asset_group_signal": assetGroupSignalFamily(), "listing_group": listingGroupFamily(),
		"asset_set":      {create: fixed(operate), remove: fixed(admin), other: public},
		"asset_set_link": assetSetLinkFamily(), "asset_set_member": assetSetLinkFamily(),
		"shared_set": restrictionFamily(), "shared_set_link": restrictionFamily(),
		"negative": restrictionFamily(), "negative_list": negativeListFamily(),
		"entity": entityFamily(), "goal": goalFamily(), "customer": customerFamily(),
		"value_rule": valueRuleFamily(), "conversion_action": conversionActionFamily(),
		"account_budget": accountBudgetFamily(), "rec_subscription": subscriptionFamily(),
		// Budget network settings compare with the account's effective
		// defaults, which no API shows.
		"budget_network": {create: fixed(spend), remove: fixed(spend), other: spend},
	}
}
