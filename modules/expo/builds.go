package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// build is one build of a project, as far as a query asks for it.
type build struct {
	Platform     string    `json:"platform"`
	Status       string    `json:"status"`
	Profile      string    `json:"buildProfile"`
	AppVersion   string    `json:"appVersion"`
	BuildVersion string    `json:"appBuildVersion"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// result is the atlas's word for where the build stands, and empty for a status this
// module doesn't know. Expo has one failure, ERRORED: a build that ran and did not pass.
func (b build) result() string {
	switch b.Status {
	case "NEW", "IN_QUEUE":
		return "queued"
	case "IN_PROGRESS", "PENDING_CANCEL":
		return "running"
	case "FINISHED":
		return "passed"
	case "ERRORED":
		return "failed"
	case "CANCELED":
		return "cancelled"
	}
	return ""
}

// platforms are those Expo builds for, by its own word for each, and what people call them.
var platforms = map[string]string{"IOS": "iOS", "ANDROID": "Android"}

// latestBuild reads the newest build of a project on one platform, and of one profile
// where that is named.
func latestBuild(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	expo, err := atlas(ctx, run, q.Question)
	if err != nil {
		return module.CheckAnswer{}, err
	}
	platform, profile := strings.ToUpper(q.Args["platform"]), q.Args["profile"]
	filter := map[string]any{"platform": platform}
	if profile != "" {
		filter["buildProfile"] = profile
	}
	var data struct {
		App struct {
			ByFullName *struct {
				Builds []build `json:"builds"`
			} `json:"byFullName"`
		} `json:"app"`
	}
	project := "@" + q.Company.Text("account") + "/" + q.Args["project"]
	err = expo.ask(ctx, "LatestBuild", `($project: String!, $filter: BuildFilter) { app { byFullName(fullName: $project) { `+
		`builds(offset: 0, limit: 1, filter: $filter) { platform status buildProfile appVersion appBuildVersion updatedAt } } } }`,
		map[string]any{"project": project, "filter": filter}, &data)
	switch {
	case said(err, module.OutcomeGone):
		return module.CheckAnswer{}, nil
	case err != nil:
		return module.CheckAnswer{}, err
	case data.App.ByFullName == nil || len(data.App.ByFullName.Builds) == 0:
		return module.CheckAnswer{}, nil
	}
	b := data.App.ByFullName.Builds[0]
	// THE FILTER IS EXPO'S TO APPLY, so a build of another platform or profile is a wrong
	// answer and no reading.
	if b.Platform != platform || profile != "" && b.Profile != profile {
		return module.CheckAnswer{}, fmt.Errorf("asked for a build for %s of the profile %q, and Expo answered with one for %s of %q", platform, profile, b.Platform, b.Profile)
	}
	values := map[string]string{}
	for name, value := range map[string]string{"status": b.Status, "app_version": b.AppVersion, "build_version": b.BuildVersion} {
		if value != "" {
			values[name] = value
		}
	}
	if !b.UpdatedAt.IsZero() {
		values["updated_at"] = b.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return module.CheckAnswer{Values: values, Pending: b.result() == "queued" || b.result() == "running"}, nil
}

// readsBuilds is whether the atlas's robot is still one that may only view.
func readsBuilds(ctx context.Context, run *module.Run, q module.HoldsQuestion) (bool, error) {
	_, err := atlas(ctx, run, q.Question)
	if _, no := errors.AsType[*module.Refused](err); no {
		return false, nil
	}
	return err == nil, err
}
