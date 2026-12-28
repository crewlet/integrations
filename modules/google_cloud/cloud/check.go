package cloud

import (
	"context"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

const servicesGet = "serviceusage.services.get"

// apiEnabled is whether an API is on in a project.
var apiEnabled = module.Check{
	Read: func(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
		g := googleOf(run, q.Question)
		var is struct {
			State string `json:"state"`
		}
		project := strings.TrimPrefix(q.Args["project"], projectKey(""))
		if err := g.get(ctx, servicesAPI+project+"/services/"+q.Args["service"], &is); err != nil {
			return module.CheckAnswer{}, g.changing(err, project)
		}
		out := module.CheckAnswer{Values: map[string]string{}}
		if is.State == "ENABLED" || is.State == "DISABLED" { // any other says nothing
			out.Values["state"] = is.State
		}
		return out, nil
	},
	// EACH OF THE PROJECTS HAS TO LET CREWLET LOOK: the check is offered for all of them.
	Holds: func(ctx context.Context, run *module.Run, q module.HoldsQuestion) (bool, error) {
		g := googleOf(run, q.Question)
		all, err := g.projects(ctx)
		if err != nil {
			return false, g.signingIn(err)
		}
		may, err := each(all, func(p prepared) (bool, error) {
			var may struct {
				Permissions []string `json:"permissions"`
			}
			no := g.post(ctx, projectsAPI+p.ID+":testIamPermissions", map[string]any{"permissions": []string{servicesGet}}, &may)
			if answered(no, module.OutcomeForbidden) {
				return false, nil
			}
			return slices.Contains(may.Permissions, servicesGet), no
		})
		if err != nil {
			return false, g.signingIn(err)
		}
		return len(may) > 0 && !slices.Contains(may, false), nil
	},
}
