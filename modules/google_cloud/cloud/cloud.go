// Package cloud is Google Cloud: it gives each agent a service account of its own, writes the
// script that sets a company's projects up, and lists what those projects run.
//
// NO KEY IS STORED AT GOOGLE OR DOWNLOADED FROM IT. The identity project trusts what the engine
// signs, that opens the provisioner, and the provisioner asks for each agent's token, which lasts
// an hour. On a project that agents work in, the provisioner may change a binding only where one
// of the conditions that the script writes lists its role.
package cloud

import "github.com/crewlet/integrations/sdk/go/module"

// Program is what the module answers for Google Cloud.
func Program() module.Program {
	return module.Program{
		Company:  company,
		Draw:     draw,
		Options:  options,
		Accounts: accounts,
		Change:   change,
		Checks:   map[string]module.Check{"api_enabled": apiEnabled},
		Atlas: map[string]module.AtlasPart{
			"projects":  projectsPart,
			"resources": resourcesPart,
		},
	}
}
