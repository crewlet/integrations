// Package play is Google Play: apps and their reviews, listings, releases, prices and buyers,
// vitals and the monthly reports.
//
// An app is what an agent is narrowed to, by its package name. A person invites the agent's
// account in Play Console with the permissions of its level, or Crewlet does once an admin has signed
// in ([invite]). Every call is held to the agent's apps before it goes out ([made]).
//
// # Edits
//
// What Google Play shows of an app is changed in an edit: a draft that is opened, filled and
// committed. AN AGENT NEVER NAMES ONE. A plan opens the edit, makes the changes and commits it
// ([commit]), and until the commit nothing has changed. A read of what only an edit shows opens
// one and throws it away ([inEdit]).
//
// GOOGLE KEEPS ONE EDIT FOR EACH USER OF AN APP, and a commit by anybody ends all the others. Each
// agent is a user of its own, so none ends another's. But two reads of one agent can, and so can
// somebody's commit in the middle of one. A read then begins again.
//
// A plan is made in one edit and sent in the next. So what somebody commits in the second between
// them is not seen, and the call puts its own track, language or images in its place.
//
// # What a change is judged by
//
// By what is there now. A draft, a halt and a product that nobody can buy yet are changed at once.
// What customers or testers see asks as public, and so does whatever ends a review of Google's
// that is still going on. What has to do with a buyer's money, taxes, keys and people asks as the
// administration that it is.
//
// NOTHING HERE SPENDS IN A DAY, so no limit of the company's fits a refund. An administrator reads
// what the buyer paid, and allows that.
package play

import (
	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// Program answers for the product google_play.
func Program() module.Program {
	setup := growth.Setup{At: catalog.At, APIs: []string{"androidpublisher.googleapis.com", "playdeveloperreporting.googleapis.com"}}
	return module.Program{
		Company: setup.Check, Options: offered, Accounts: identity.Accounts, Change: identity.Change,
		Tools: map[string]module.Tool{
			"operations":  catalog.Search,
			"apps":        apps,
			"reviews":     reviews,
			"listing":     listing,
			"tracks":      tracks,
			"vitals":      vitals,
			"report":      report,
			"read":        read,
			"try_changes": tryChanges,
		},
		Plans: map[string]module.Plan{
			"halt_release":     haltRelease,
			"release":          release,
			"reply_to_reviews": reply,
			"update_listing":   updateListing,
			"update_images":    updateImages,
			"change":           change,
			"administer":       change,
		},
		Checks: map[string]module.Check{
			"track":         {Read: trackNow, Holds: looks},
			"app_reachable": {Read: reachable, Holds: looks},
		},
		Atlas: map[string]module.AtlasPart{"apps": onAtlas},
	}
}
