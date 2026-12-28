package meta

import "slices"

// rulesOf are the updates and the requests to make something that come to less, or to more, by
// what they set. A field that none names comes to the most that the operation does.
var rulesOf = map[string][]Rule{
	"ad.update": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Admin: []string{"ARCHIVED", "DELETED"}}, "status"),
		of(Rule{Class: Public, While: Inactive}, "creative", "creative_asset_groups_spec", "creative_automation_spec", "creative_audience_pairing_persona"),
		of(Rule{Class: Spend, Lower: true}, "bid_amount"),
		of(Rule{Class: Spend, Lower: true, Within: Daily, Unlimited: []string{"0"}}, "ad_schedule_end_time"),
		of(Rule{Class: Spend}, "ad_schedule_start_time"),
		of(Rule{Class: Spend, Unread: true}, "adset_spec", "audience_id"),
		of(Rule{Class: Operate}, "engagement_audience", "tracking_specs", "conversion_domain", "display_sequence", "priority", "name", "adlabels"),
		of(Rule{Class: Operate, Unread: true}, "draft_adgroup_id", "include_demolink_hashes"),
		of(Rule{Class: Read, Unread: true}, "execution_options"),
	),
	"ad.copies.update": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Unread: true}, "status_option"),
	),
	"ad_account.account_controls.create": slices.Concat(
		of(Rule{Class: Spend, Unread: true}, "audience_controls", "placement_controls", "placement_controls_per_objective"),
	),
	"ad_account.adcreatives.create": slices.Concat(
		of(Rule{Class: Read, Unread: true}, "execution_options"),
	),
	"ad_account.adrules_library.create": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"DISABLED"}, Unread: true}, "status"),
		of(Rule{Class: Spend, While: PausesOnly, Unread: true}, "execution_spec"),
	),
	"ad_account.ads.create": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Unread: true}, "status"),
		of(Rule{Class: Read, Unread: true}, "execution_options"),
	),
	"ad_account.adsets.create": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Unread: true}, "status"),
		of(Rule{Class: Read, Unread: true}, "execution_options"),
	),
	"ad_account.brand_safety_content_filter_levels.update": slices.Concat(
		of(Rule{Class: Spend, Unread: true}, "brand_safety_content_filter_levels"),
	),
	"ad_account.campaigns.create": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Unread: true}, "status"),
		of(Rule{Class: Read, Unread: true}, "execution_options"),
	),
	"ad_account.value_rule_set.create": slices.Concat(
		of(Rule{Class: Spend, Unread: true}, "rules"),
		of(Rule{Class: Operate, Unread: true}, "name"),
	),
	"ad_creative.update": slices.Concat(
		of(Rule{Class: Admin}, "status"),
		of(Rule{Class: Operate}, "name", "adlabels"),
	),
	"ad_rule.update": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"DISABLED"}, Admin: []string{"DELETED"}}, "status"),
		of(Rule{Class: Spend, While: PausesOnly}, "execution_spec", "evaluation_spec", "schedule_spec"),
		of(Rule{Class: Operate}, "name"),
	),
	"ad_set.update": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Admin: []string{"ARCHIVED", "DELETED"}}, "status"),
		of(Rule{Class: Spend, Lower: true}, "daily_budget", "lifetime_budget", "daily_min_spend_target", "lifetime_min_spend_target", "lifetime_imps",
			"bid_amount", "bid_adjustments", "relative_value", "existing_customer_budget_percentage", "max_budget_spend_percentage",
			"min_budget_spend_percentage"),
		of(Rule{Class: Spend, Lower: true, Within: Daily, Unlimited: []string{"0"}}, "end_time"),
		of(Rule{Class: Spend, Lower: true, Unlimited: []string{"", "0"}}, "daily_spend_cap", "lifetime_spend_cap"),
		of(Rule{Class: Spend, Lower: true, Unread: true}, "daily_imps", "time_stop"),
		of(Rule{Class: Spend, Safe: []string{"COST_CAP", "LOWEST_COST_WITH_BID_CAP", "LOWEST_COST_WITH_MIN_ROAS"}}, "bid_strategy"),
		of(Rule{Class: Spend}, "bid_constraints", "multi_optimization_goal_weight", "start_time", "adset_schedule", "targeting", "placement_soft_opt_out",
			"frequency_control_specs", "optimization_goal", "optimization_sub_event", "billing_event", "destination_type", "ad_set_goal", "rf_prediction_id",
			"automatic_manual_state", "full_funnel_exploration_mode", "is_dc_follow_optimized", "is_ba_skip_delayed_eligible",
			"is_sequenced_conversion_creation", "live_video_ad_campaign_config"),
		of(Rule{Class: Spend, Safe: []string{""}}, "value_rule_set_id", "value_rules_applied", "trending_topics_spec"),
		of(Rule{Class: Spend, Unread: true}, "time_start", "rb_prediction_id", "campaign_spec", "tune_for_category"),
		of(Rule{Class: Spend, Safe: []string{"standard", "[\"standard\"]"}}, "pacing_type"),
		of(Rule{Class: Spend, Safe: []string{""}, Unread: true}, "budget_schedule_specs"),
		of(Rule{Class: Spend, Safe: []string{"false"}}, "is_budget_schedule_enabled"),
		of(Rule{Class: Public}, "promoted_object", "dsa_beneficiary", "dsa_payor", "regional_regulation_identities", "regional_regulated_categories"),
		of(Rule{Class: Operate}, "creative_sequence", "creative_sequence_repetition_pattern", "time_based_ad_rotation_id_blocks",
			"time_based_ad_rotation_intervals", "attribution_spec", "campaign_attribution", "multi_event_conversion_attribution_window_seconds",
			"is_incremental_attribution_enabled", "name", "adlabels"),
		of(Rule{Class: Admin, Unread: true}, "is_sac_cfca_terms_certified"),
		of(Rule{Class: Read, Unread: true}, "execution_options"),
	),
	"ad_set.copies.update": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Unread: true}, "status_option"),
		of(Rule{Class: Spend, While: Paused, Unread: true}, "deep_copy"),
	),
	"ad_video.update": slices.Concat(
		of(Rule{Class: Operate, Unread: true}, "name", "expire_now"),
		of(Rule{Class: Operate}, "custom_labels", "content_tags", "content_category", "expiration"),
		of(Rule{Class: Public, Safe: []string{"false"}}, "published"),
	),
	"ads_value_adjustment_rule_collection.update": slices.Concat(
		of(Rule{Class: Spend, Unread: true}, "rules"),
		of(Rule{Class: Spend}, "is_default_setting"),
		of(Rule{Class: Operate}, "name"),
	),
	"campaign.update": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Admin: []string{"ARCHIVED", "DELETED"}}, "status"),
		of(Rule{Class: Spend, Lower: true}, "daily_budget", "lifetime_budget"),
		of(Rule{Class: Spend, Lower: true, Within: Daily, Unlimited: []string{"0"}}, "stop_time"),
		of(Rule{Class: Spend, Lower: true, Unlimited: []string{"", "0"}}, "spend_cap"),
		of(Rule{Class: Spend, Lower: true, Unread: true}, "adset_budgets", "adset_bid_amounts"),
		of(Rule{Class: Spend, Safe: []string{"COST_CAP", "LOWEST_COST_WITH_BID_CAP", "LOWEST_COST_WITH_MIN_ROAS"}}, "bid_strategy"),
		of(Rule{Class: Spend}, "start_time", "frequency_control_specs", "objective", "smart_promotion_type", "is_pca_unified", "special_ad_categories",
			"special_ad_category", "special_ad_category_country", "is_direct_send_campaign", "is_message_campaign"),
		of(Rule{Class: Spend, Safe: []string{""}, Unread: true}, "budget_schedule_specs"),
		of(Rule{Class: Spend, Safe: []string{"false"}}, "is_budget_schedule_enabled", "is_adset_budget_sharing_enabled", "budget_rebalance_flag",
			"is_reels_trending_ads_enabled", "is_meta_moment_maker_enabled"),
		of(Rule{Class: Spend, Safe: []string{"standard", "[\"standard\"]"}}, "pacing_type"),
		of(Rule{Class: Spend, Unread: true}, "migrate_to_advantage_plus"),
		of(Rule{Class: Public}, "promoted_object"),
		of(Rule{Class: Operate, Unread: true}, "iterative_split_test_configs"),
		of(Rule{Class: Operate}, "is_skadnetwork_attribution", "name", "adlabels"),
		of(Rule{Class: Read, Unread: true}, "execution_options"),
	),
	"campaign.copies.update": slices.Concat(
		of(Rule{Class: Spend, Safe: []string{"PAUSED"}, Unread: true}, "status_option"),
		of(Rule{Class: Spend, While: Paused, Unread: true}, "deep_copy"),
	),
	"high_demand_period.update": slices.Concat(
		of(Rule{Class: Spend, Lower: true}, "budget_value", "time_end"),
		of(Rule{Class: Spend}, "time_start"),
	),
	"publisher_block_list.update": slices.Concat(
		of(Rule{Class: Spend, Unread: true}, "spec"),
	),
	"custom_audience.update": slices.Concat(
		of(Rule{Class: Spend, While: Unused}, "rule", "lookalike_spec", "retention_days", "rule_aggregation"),
		of(Rule{Class: Spend, While: Unused, Unread: true}, "inclusions", "inclusionOperator", "event_sources", "countries", "product_set_id",
			"parent_audience_id", "exclusions"),
		of(Rule{Class: Operate}, "name", "description", "audience_labels", "opt_out_link", "customer_file_source", "rev_share_policy_id"),
		of(Rule{Class: Operate, Unread: true}, "tags", "allowed_domains", "claim_objective", "content_type", "use_for_products", "use_in_campaigns",
			"acting_account_id", "enable_fetch_or_create", "event_source_group"),
	),
	"custom_audience.users.update": slices.Concat(
		of(Rule{Class: Spend, While: Unused, Unread: true}, "payload"),
	),
	"custom_audience.usersreplace.update": slices.Concat(
		of(Rule{Class: Spend, While: Unused, Unread: true}, "payload"),
	),
	"product_set.update": slices.Concat(
		of(Rule{Class: Public}, "filter", "ordering_info"),
		of(Rule{Class: Public, Unread: true}, "publish_to_shops", "metadata"),
		of(Rule{Class: Operate}, "name", "retailer_id"),
	),
	"leadgen_form.update": slices.Concat(
		of(Rule{Class: Public, Safe: []string{"ARCHIVED"}}, "status"),
	),
	"canvas.update": slices.Concat(
		of(Rule{Class: Public, Safe: []string{"false"}}, "is_published"),
		of(Rule{Class: Operate}, "name"),
	),
	"comment.update": slices.Concat(
		of(Rule{Class: Operate}, "is_hidden"),
		of(Rule{Class: Public}, "message"),
		of(Rule{Class: Public, Unread: true}, "attachment_id"),
	),
	"page.canvases.create": slices.Concat(
		of(Rule{Class: Public, Safe: []string{"false"}, Unread: true}, "is_published"),
		of(Rule{Class: Operate, Unread: true}, "name"),
	),
	"page.welcome_message_flows.create": slices.Concat(
		of(Rule{Class: Public, Unread: true}, "flow_id"),
	),
	"page_post.update": slices.Concat(
		of(Rule{Class: Operate}, "is_hidden"),
		of(Rule{Class: Public, Safe: []string{"false"}}, "is_published"),
		of(Rule{Class: Public, Safe: []string{"false"}, Unread: true}, "is_pinned"),
		of(Rule{Class: Public}, "message"),
	),
	"ig_comment.update": slices.Concat(
		of(Rule{Class: Operate, Unread: true}, "hide"),
	),
	"ig_media.update": slices.Concat(
		of(Rule{Class: Public, Safe: []string{"false"}, Unread: true}, "comment_enabled"),
	),
	"ig_user.welcome_message_flows.create": slices.Concat(
		of(Rule{Class: Public, Unread: true}, "flow_id"),
	),
}

// eased are the operations that come to [Operate] alone in one state of what they are made to.
var eased = map[string]State{
	"ad.copies.update":                     Paused,
	"ad_account.adrules_library.create":    PausesOnly,
	"ad_account.ads.create":                Paused,
	"ad_account.adsets.create":             Paused,
	"ad_account.asyncadrequestsets.create": Paused,
	"ad_account.campaigns.create":          Paused,
	"ad_rule.execute.update":               PausesOnly,
	"ad_set.copies.update":                 Paused,
	"campaign.copies.update":               Paused,
	"custom_audience.update":               Unused,
	"custom_audience.users.update":         Unused,
	"custom_audience.usersreplace.update":  Unused,
	"ads_pixel.events.create":              TestEvents,
	"canvas.update":                        Draft,
	"page.canvases.create":                 Draft,
	"page.feed.create":                     Unpublished,
	"page.welcome_message_flows.create":    New,
	"ig_user.welcome_message_flows.create": New,
}
