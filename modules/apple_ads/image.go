package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// brands is what Apple takes images for. An app's are its App Store pages'.
const brands = "BUSINESS_BRAND"

// uploadImage plans a new image of a brand on Apple Maps. No ad shows it yet, so it is added
// at once. Apple has no read of a brand that says whose it is, and holds it to the ad account
// itself.
func uploadImage(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Brand   string      `json:"brand"`
		Image   module.File `json:"image"`
		Account string      `json:"account"`
	}
	var none module.PlanAnswer
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	switch {
	case !isID(a.Brand):
		return none, refuse("%q is no brand's ID. Read it with getAdvertiserResources.", inLine(a.Brand, 40))
	case !strings.HasPrefix(a.Image.Type, "image/"):
		return none, refuse("%s is no image. Apple takes PNG, JPG and HEIC.", inLine(a.Image.Name, 80))
	}
	op, _ := apple.Find(upload)
	d := deskOf(run, q.Agent, q.Now)
	defer d.spent(ctx)
	if err := d.enter(ctx, op, a.Account); err != nil {
		return none, err
	}
	var form module.Multipart
	form.Add("promotedObjectId", a.Brand)
	form.Add("promotedObjectType", brands)
	form.AddFile("file", "args.image", a.Image)
	req, err := form.Request(ctx, http.MethodPost, origin+op.Path)
	if err != nil {
		return none, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-AP-Context", "adAccountId="+d.at.ID)
	return module.PlanAnswer{
		Class:   module.ClassOperate,
		To:      "add the image " + inLine(a.Image.Name, 40) + d.where(),
		Account: module.PlanAccount{ID: d.at.ID, Name: d.at.Name},
		Changes: []module.PlanChange{{About: "brand " + inLine(a.Brand, 60), Fields: []module.PlanField{{Name: "image", Label: "Image", After: inLine(a.Image.Name, 200)}}}},
		Writes:  []module.PlanWrite{{As: "company", Request: req, Answer: map[string]string{"id": "result.id"}}},
	}, nil
}
