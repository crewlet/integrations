package play

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// taxes are the fields that say how a product is taxed and which laws it is sold under.
var taxes = []string{"taxAndComplianceSettings", "managedProductTaxesAndComplianceSettings"}

// classOf is the class that a call comes to, on what it changes as that is now: was, which is nil
// where there is nothing, or where nobody can read it. WHAT NOBODY HAS SEEN IS OF THE CLASS OF WHAT
// CUSTOMERS SEE.
func classOf(call *growth.Call, was map[string]any) growth.Class {
	if call.Op.Most == growth.Admin && taxed(call, was) {
		return growth.Admin
	}
	var quiet bool
	switch strings.TrimPrefix(call.Op.ID, inPublisher) {
	case "edits.tracks.patch", "edits.tracks.update":
		quiet = was != nil && draftsOrHalts(was, call.Body)
	case "monetization.subscriptions.patch":
		quiet = was != nil && !sold(was, "basePlans")
	case "monetization.onetimeproducts.patch":
		quiet = was != nil && !sold(was, "purchaseOptions")
	case "monetization.subscriptions.basePlans.offers.patch":
		quiet = was != nil && growth.Lookup(was, "state") != "ACTIVE"
	case "inappproducts.insert":
		quiet = !active(call.Body)
	case "inappproducts.patch", "inappproducts.update":
		quiet = was != nil && !active(was) && !active(call.Body)
	default:
		return call.Op.Class
	}
	if quiet {
		return growth.Operate
	}
	return growth.Public
}

func active(product map[string]any) bool {
	status, _ := growth.Lookup(product, "status").(string)
	return strings.EqualFold(status, "active")
}

// sold reports whether anybody can buy one of a product's base plans or purchase options.
func sold(product map[string]any, field string) bool {
	list, _ := growth.Lookup(product, field).([]any)
	return slices.ContainsFunc(list, func(v any) bool {
		one, _ := v.(map[string]any)
		return growth.Lookup(one, "state") == "ACTIVE"
	})
}

// taxed reports whether a call can change how a product is taxed: it says so, or its mask does, or
// it puts the whole product in the place of one that has such a setting.
func taxed(call *growth.Call, was map[string]any) bool {
	whole := call.Op.Method == http.MethodPut
	for name, values := range call.Query {
		if growth.LowerCamel(name) == "updateMask" {
			mask := strings.Join(values, ",")
			whole = whole || strings.Contains(mask, "*")
			if names(mask) {
				return true
			}
		}
	}
	return has(call.Body) || whole && has(was)
}

func names(mask string) bool {
	return slices.ContainsFunc(taxes, func(field string) bool { return strings.Contains(growth.LowerCamel(mask), field) })
}

// has reports whether a tax setting stands anywhere in v, or in a mask of a batch in it. A mask that
// is a * there is taken for one, since a batch says nowhere what is there now.
func has(v any) bool {
	switch v := v.(type) {
	case []any:
		return slices.ContainsFunc(v, has)
	case map[string]any:
		for name, one := range v {
			as := growth.LowerCamel(name)
			mask, _ := one.(string)
			if slices.Contains(taxes, as) || as == "updateMask" && (names(mask) || strings.Contains(mask, "*")) || has(one) {
				return true
			}
		}
	}
	return false
}

// draftsOrHalts reports whether a change of a track only drafts or halts. Each release that it has
// is a draft, or a halt of one that is rolling out, or as it is on the track. Each release of the
// track that is no draft is still in it, since leaving one out can take it back.
func draftsOrHalts(was, body map[string]any) bool {
	now, next := releasesOf(was), releasesOf(body)
	for _, one := range now {
		if one["status"] != "draft" && releaseWith(next, one["versionCodes"]) == nil {
			return false
		}
	}
	for _, one := range next {
		is := releaseWith(now, one["versionCodes"])
		switch {
		case one["status"] == "draft" && (is == nil || is["status"] == "draft"):
		case one["status"] == "halted" && is != nil && (is["status"] == "inProgress" || is["status"] == "halted") && alike(is, one, "status"):
		case is != nil && alike(is, one, ""):
		default:
			return false
		}
	}
	return len(next) > 0
}

// releasesOf are a track's releases, each with its fields in the spelling of Google's JSON.
func releasesOf(track map[string]any) []map[string]any {
	list, _ := growth.Lookup(track, "releases").([]any)
	var out []map[string]any
	for _, v := range list {
		one, is := v.(map[string]any)
		if !is {
			one = map[string]any{}
		}
		out = append(out, spelled(one).(map[string]any))
	}
	return out
}

// spelled is v with the names of its fields in the spelling of Google's JSON, and nothing in it
// shared with v.
func spelled(v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i, one := range v {
			out[i] = spelled(one)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for name, one := range v {
			out[growth.LowerCamel(name)] = spelled(one)
		}
		return out
	}
	return v
}

// releaseWith is the release with exactly these version codes, and nil where there is none.
func releaseWith(all []map[string]any, codes any) map[string]any {
	want := codesOf(codes)
	i := slices.IndexFunc(all, func(one map[string]any) bool { return want != "" && codesOf(one["versionCodes"]) == want })
	if i < 0 {
		return nil
	}
	return all[i]
}

// codesOf are version codes in one line, in order. Google writes them as texts, and takes numbers.
func codesOf(v any) string {
	list, _ := v.([]any)
	var out []string
	for _, code := range list {
		out = append(out, strings.TrimLeft(fmt.Sprint(code), "0"))
	}
	slices.SortFunc(out, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	return strings.Join(out, ", ")
}

// alike reports whether two releases are the same but for one field.
func alike(a, b map[string]any, but string) bool {
	plain := func(one map[string]any) map[string]any {
		out := maps.Clone(one)
		out["versionCodes"] = codesOf(out["versionCodes"])
		delete(out, but)
		return out
	}
	return same(plain(a), plain(b))
}

// same reports whether two values of Google's JSON say the same. A number can be written as a text.
func same(a, b any) bool { return reflect.DeepEqual(written(a), written(b)) }

func written(v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i, one := range v {
			out[i] = written(one)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for name, one := range v {
			out[growth.LowerCamel(name)] = written(one)
		}
		return out
	case json.Number, float64, int:
		return fmt.Sprint(v)
	}
	return v
}
