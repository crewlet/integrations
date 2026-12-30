package cloud

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The parts of the setup script. A word between two @ is filled in by [written]: the form holds
// each of the company's to a plain word, so that none can say anything to a shell.
var (
	//go:embed script/helpers.sh
	helpersPart string
	//go:embed script/setup.sh
	setupPart string
	//go:embed script/prepare.sh
	preparePart string
	//go:embed script/atlas.sh
	atlasPart string
)

// provider prints what the form asks for, as the script's last line.
const provider = `gcloud iam workload-identity-pools providers describe "${PROVIDER[@]}" --format='value(name)'` + "\n"

// draw writes the script. It is safe to run again, and brings everything it makes up to date:
// first the identity project, then each project that agents may work in, and the provider's name
// at its end. ALL OF IT IS IN A SUBSHELL, so that one that stops does not close Cloud Shell.
func draw(_ context.Context, _ *module.Run, q module.DrawQuestion) (module.DrawAnswer, error) {
	c := q.Company
	if !c.Has("identity_project") {
		return module.DrawAnswer{}, &module.Refused{Said: "The script has the Identity project ID in it.", Remedy: "Type that first"}
	}
	parts := []string{helpersPart, setupPart}
	if projects := c.List("projects"); len(projects) > 0 {
		parts = append(parts, preparePart)
	}
	if c.On("atlas_read") {
		parts = append(parts, atlasPart)
	}
	jwks := c.Text("key.jwks")
	if jwks == "" || strings.Contains(jwks, "\n") {
		return module.DrawAnswer{}, fmt.Errorf("the public half of the key is no single line")
	}
	text := written(strings.Join(append(parts, provider), "\n"), c.Text("identity_project"), jwks, c.List("projects"), c.List("grant_roles"))
	return module.DrawAnswer{Text: "(\n" + text + ")\n"}, nil
}

func written(text, identity, jwks string, projects, grants []string) string {
	quoted := func(roles []string) string {
		if len(roles) == 0 {
			return ""
		}
		return "'" + strings.Join(roles, "', '") + "'"
	}
	return strings.NewReplacer(
		"@identity@", identity, "@jwks@", jwks, "@apis@", strings.Join(identityAPIs, " "), "@enable@", enable,
		"@agent@", madeForAgent, "@reader@", readerAbout,
		"@viewer@", quoted(levels[0].roles), "@operator@", quoted(levels[1].roles), "@administer@", quoted(levels[2].roles),
		"@may@", strings.Join(operatorMay, ","), "@grants@", quoted(tidy(grants)), "@projects@", strings.Join(projects, " "),
	).Replace(text)
}
