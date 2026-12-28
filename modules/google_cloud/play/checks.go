package play

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// looks reports whether there is an account that looks for the company.
func looks(_ context.Context, _ *module.Run, q module.HoldsQuestion) (bool, error) {
	return q.Company.Has(growth.ReaderID), nil
}

// checked is the app that a check is about.
func checked(q module.CheckQuestion) (string, error) {
	name := strings.TrimPrefix(q.Args["app"], key(""))
	if named := q.Company.List("apps"); !isPackage(name) || len(named) > 0 && !slices.Contains(named, name) {
		return "", growth.Refuse("%s is not one of the company's apps at Google Play.", growth.Line(name, 160))
	}
	return name, readable(q.Question)
}

// trackNow is the newest release of a track: how it stands, and its version codes.
func trackNow(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	out := module.CheckAnswer{Values: map[string]string{}}
	name, err := checked(q)
	if err != nil {
		return out, err
	}
	all, err := tracksOf(ctx, run.HTTP(asLooker), name)
	if err != nil {
		return out, growth.Told(err, catalog.At)
	}
	i := slices.IndexFunc(all, func(one map[string]any) bool { return one["track"] == q.Args["track"] })
	if i < 0 {
		return out, nil // a track that is not there has no release
	}
	var newest map[string]any
	top := int64(-1)
	for _, one := range releasesOf(all[i]) {
		codes := strings.Split(codesOf(one["versionCodes"]), ", ")
		if code, err := strconv.ParseInt(codes[len(codes)-1], 10, 64); err == nil && code > top {
			newest, top = one, code
		}
	}
	if newest == nil {
		return out, nil
	}
	status, _ := newest["status"].(string)
	out.Values["status"], out.Values["version_codes"] = status, strings.ReplaceAll(codesOf(newest["versionCodes"]), ", ", "+")
	out.Pending = status == "inProgress"
	return out, nil
}

// reachable is whether Google Play answers for an app.
func reachable(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	out := module.CheckAnswer{Values: map[string]string{}}
	name, err := checked(q)
	if err != nil {
		return out, err
	}
	says, err := lets(ctx, run.HTTP(asLooker), name)
	if err != nil {
		return out, growth.Told(err, catalog.At)
	}
	out.Values["reachable"], out.Values["reason"] = strconv.FormatBool(says == answers), says
	return out, nil
}
