package main

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
)

// drafts are the states in which nobody outside the team sees a thing yet: a version still
// in the making, a draft of an event, a page or an experiment, a product never approved.
var drafts = []string{
	"PREPARE_FOR_SUBMISSION", "READY_FOR_REVIEW", "DEVELOPER_REJECTED", "REJECTED", "METADATA_REJECTED", "INVALID_BINARY",
	"DRAFT", "MISSING_METADATA", "WAITING_FOR_UPLOAD", "READY_TO_SUBMIT", "DEVELOPER_ACTION_NEEDED",
}

// stateNames are the attributes that Apple gives a state in.
var stateNames = []string{"appVersionState", "appStoreState", "eventState", "state"}

// holders are the relations from a thing to what holds it, whose state decides who sees it,
// nearest first.
var holders = []string{
	"localization", "appScreenshotSet", "appPreviewSet", "appStoreVersionLocalization", "appCustomProductPageLocalization",
	"appStoreVersionExperimentTreatmentLocalization", "appEventLocalization", "appStoreVersionExperimentTreatment",
	"version", "appStoreVersion", "appCustomProductPageVersion", "appStoreVersionExperiment", "appStoreVersionExperimentV2",
	"appEvent", "appInfo", "inAppPurchaseV2", "inAppPurchase", "subscription", "subscriptionGroup", "retentionMessageVersion",
}

// looks is how many reads finding a state takes at the most: a screenshot, its set, the text
// that has it and the version.
const looks = 4

// class is what the call comes to as things are now. A STATE THAT CAN'T BE READ LOWERS
// NOTHING, so the call goes to whoever answers for the worst that it can be.
func (d *desk) class(ctx context.Context, c *call) apple.Class {
	class := c.op.Class
	for _, rule := range c.op.States {
		if rule.Class.Below(class) && d.in(ctx, c, rule.When) {
			class = rule.Class
		}
	}
	return class
}

// in reports whether what the call changes is known to be in that state, with all that a new
// thing is to belong to.
func (d *desk) in(ctx context.Context, c *call, state apple.State) bool {
	if state == apple.Internal {
		return d.internal(ctx, c)
	}
	known := false
	for _, of := range c.changes() {
		is, err := d.state(ctx, c, of)
		if err != nil || is != "" && slices.Contains(drafts, is) != (state == apple.Draft) {
			return false
		}
		known = known || is != ""
	}
	return known
}

// state is that of r, or of the nearest thing holding it that has one, and empty where none
// has.
func (d *desk) state(ctx context.Context, c *call, r ref) (string, error) {
	next := []ref{r}
	for n := 0; len(next) > 0 && n < looks; n++ {
		it, err := d.look(ctx, c, next[0])
		if err != nil {
			return "", err
		}
		next = next[1:]
		for _, name := range stateNames {
			if is, _ := it.Attributes[name].(string); is != "" {
				return is, nil
			}
		}
		for _, name := range holders {
			if to := it.Relationships[name].Data; to != nil {
				next = append(next, to.refs...)
			}
		}
	}
	return "", nil
}

// changes is what the call changes, or what the thing that it makes is to belong to.
func (c *call) changes() []ref {
	if c.id != "" {
		return []ref{c.target()}
	}
	var out []ref
	for name, all := range c.relatedTo() {
		if name != "app" && len(all) == 1 {
			out = append(out, all...)
		}
	}
	return out
}

// element is one resource as Apple shows it.
type element struct {
	Attributes    map[string]any      `json:"attributes"`
	Relationships map[string]relation `json:"relationships"`
}

// errUnseen is a resource that can't be looked at: Apple has no read of it, or none for the
// key's role.
var errUnseen = errors.New("it can't be looked at")

// look reads r, with what holds it, once for a run.
func (d *desk) look(ctx context.Context, c *call, r ref) (element, error) {
	path, ok := c.instance(r)
	if !ok {
		return element{}, errUnseen
	}
	return d.states.do(path, func() (element, error) {
		// APPLE GIVES NO LINK from a thing to what holds it. It has to be asked for that.
		var query url.Values
		if with := slices.DeleteFunc(slices.Clone(apple.Topology().Upward[r.Type].Rels), func(name string) bool { return !slices.Contains(holders, name) }); len(with) > 0 {
			query = url.Values{"include": {strings.Join(with, ",")}}
		}
		var doc struct {
			Data element `json:"data"`
		}
		err := d.get(ctx, path, query, &doc)
		if f, ok := errors.AsType[*fault](err); ok && f.noRole() {
			return element{}, errUnseen
		}
		return doc.Data, err
	})
}

// instance is the path at which Apple shows r: in the version that the call goes to where it
// is about r, and else in the newest. It has none for some types.
func (c *call) instance(r ref) (string, bool) {
	versions := []string{"v3", "v2", "v1"}
	if r == c.target() {
		versions = append([]string{strings.Split(c.op.Path, "/")[1]}, versions...)
	}
	for _, version := range versions {
		if op, ok := apple.Reads("/" + version + "/" + r.Type + "/{id}"); ok {
			return fill(op.Path, r.ID), true
		}
	}
	return "", false
}

// internal reports whether every beta group that the call is about is known to reach the
// team alone.
func (d *desk) internal(ctx context.Context, c *call) bool {
	var groups []string
	if of := c.target(); of.Type == "betaGroups" && of.ID != "" {
		groups = append(groups, of.ID)
	}
	if list, ok := c.body["data"].([]any); ok {
		for _, one := range list {
			r, _ := one.(map[string]any)
			if id, _ := r["id"].(string); r["type"] == "betaGroups" && id != "" {
				groups = append(groups, id)
			}
		}
	}
	if c.op.ID == "betaGroups_createInstance" {
		attributes, _ := c.data()["attributes"].(map[string]any)
		inside, _ := attributes["isInternalGroup"].(bool)
		return inside
	}
	for _, id := range groups {
		it, err := d.look(ctx, c, ref{"betaGroups", id})
		if inside, _ := it.Attributes["isInternalGroup"].(bool); err != nil || !inside {
			return false
		}
	}
	return len(groups) > 0
}
