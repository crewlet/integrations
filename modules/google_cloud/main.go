// The program of the module for Google: Google Cloud itself, and each of the products that rest
// on its sign-in.
package main

import (
	_ "time/tzdata" // Reports count their days in a time zone of their own.

	"github.com/crewlet/integrations/modules/google_cloud/admob"
	"github.com/crewlet/integrations/modules/google_cloud/ads"
	"github.com/crewlet/integrations/modules/google_cloud/adsense"
	"github.com/crewlet/integrations/modules/google_cloud/analytics"
	"github.com/crewlet/integrations/modules/google_cloud/cloud"
	"github.com/crewlet/integrations/modules/google_cloud/play"
	"github.com/crewlet/integrations/modules/google_cloud/searchconsole"
	"github.com/crewlet/integrations/sdk/go/module"
)

func main() {
	program := cloud.Program()
	program.Products = map[string]module.Program{
		"admob":            admob.Program(),
		"adsense":          adsense.Program(),
		"google_ads":       ads.Program(),
		"google_analytics": analytics.Program(),
		"google_play":      play.Program(),
		"search_console":   searchconsole.Program(),
	}
	module.Serve(program)
}
