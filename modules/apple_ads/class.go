package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
)

// edit is one field that a call sets to something else than it is.
type edit struct {
	path    string
	is, now any
}

// amount reports whether a field holds one.
func amount(path string) bool { return path == "amount" || strings.HasSuffix(path, ".amount") }

// changes are the fields that the call changes, by their paths, of one thing or of all that it
// lists. All that it sets are, where it makes something.
func (c *call) changes() []edit {
	if c.were == nil {
		return changesOf(c.body, c.was)
	}
	var out []edit
	for i, item := range c.items() {
		out = append(out, changesOf(item, c.were[i])...)
	}
	return out
}

func changesOf(body any, was map[string]any) []edit {
	var out []edit
	leaves := map[string]any{}
	flatten("", body, leaves)
	for _, path := range slices.Sorted(maps.Keys(leaves)) {
		if is := lookup(was, path); was == nil || !same(path, is, leaves[path]) {
			out = append(out, edit{path, is, leaves[path]})
		}
	}
	return out
}

// flatten puts every value of a JSON object in to, by its path. A list is a value, since Apple
// puts a list in the place of the one before it.
func flatten(at string, v any, to map[string]any) {
	of, ok := v.(map[string]any)
	if !ok || len(of) == 0 {
		if at != "" {
			to[at] = v
		}
		return
	}
	for k, one := range of {
		flatten(strings.TrimPrefix(at+"."+k, "."), one, to)
	}
}

// lookup is the value at a path, and nil where there is none.
func lookup(in map[string]any, path string) any {
	var v any = in
	for step := range strings.SplitSeq(path, ".") {
		of, _ := v.(map[string]any)
		v = of[step]
	}
	return v
}

// same reports whether two values are one: an amount by what it is worth, and an ID whether it
// is a text or a number.
func same(path string, a, b any) bool {
	if amount(path) {
		if x, err := millionths(a); err == nil {
			if y, err := millionths(b); err == nil {
				return x == y
			}
		}
	}
	if !isObject(a) && !isObject(b) {
		return scalar(a) == scalar(b)
	}
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}

// scalar is a value that is no object and no list as a text.
func scalar(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return fmt.Sprint(v)
	}
	return ""
}

// class is what the call comes to, on what it changes as that is now. What can't be read
// keeps the class that asks for more.
func (d *desk) class(ctx context.Context, c *call) apple.Class {
	switch one := c.op.One(); {
	case c.op.Updates() && !c.plain():
		return c.op.Class
	case len(one.Fields) > 0:
		class := apple.Operate
		for _, of := range c.changes() {
			class = max(class, classOf(one, of))
		}
		return class
	case c.op.Unused && d.unused(ctx, c):
		return apple.Operate
	}
	return c.op.Class
}

// plain reports whether an update of several things says nothing but what each is set to, and
// whether each was read. Only then the fields say what the call comes to.
func (c *call) plain() bool {
	body, _ := c.body.(map[string]any)
	list, _ := body["items"].([]any)
	only := func(of map[string]any, names ...string) bool {
		for k := range of {
			if !slices.Contains(names, k) {
				return false
			}
		}
		return true
	}
	return only(body, "items", "allowPartialSuccess") && !slices.ContainsFunc(list, func(v any) bool {
		item, _ := v.(map[string]any)
		_, sets := item["data"].(map[string]any)
		return !sets || !only(item, "data", "correlationId")
	}) && !slices.ContainsFunc(c.were, func(was map[string]any) bool { return was == nil })
}

// classOf is what one change of an update comes to.
func classOf(op apple.Operation, one edit) apple.Class {
	i := slices.IndexFunc(op.Fields, func(f apple.Field) bool { return f.Path == one.path })
	if i < 0 {
		return op.Class
	}
	switch f := op.Fields[i]; {
	case f.Any, f.Safe != "" && scalar(one.now) == f.Safe:
		return apple.Operate
	case f.Lower:
		is, err1 := millionths(one.is)
		now, err2 := millionths(one.now)
		if err1 == nil && err2 == nil && now < is {
			return apple.Operate
		}
	}
	return op.Class
}

// mostPages is how many pages of ads or ad groups are looked through for one that uses a
// thing. Where there are more, nobody knows.
const mostPages = 20

// unused reports whether no ad shows what the call changes. A creative that is being made is
// in no ad yet.
func (d *desk) unused(ctx context.Context, c *call) bool {
	if c.op.Method == http.MethodPost {
		return true
	}
	used := false
	var more bool
	var err error
	switch c.op.Kind() {
	case "creatives":
		more, err = every(ctx, d.api, "/v1/ads/query", d.at.ID, nil, mostPages, func(ad struct {
			CreativeID text `json:"creativeId"`
		}) (bool, error) {
			used = used || string(ad.CreativeID) == c.id
			return !used, nil
		})
	case "location-groups":
		more, err = every(ctx, d.api, "/v1/adgroups/query", d.at.ID, nil, mostPages, func(group struct {
			Targeting struct {
				LocationGroup struct {
					Include, Exclude []text
				} `json:"locationGroup"`
			} `json:"targeting"`
		}) (bool, error) {
			by := group.Targeting.LocationGroup
			used = used || slices.Contains(slices.Concat(by.Include, by.Exclude), text(c.id))
			return !used, nil
		})
	default:
		return false
	}
	return !used && !more && err == nil
}
