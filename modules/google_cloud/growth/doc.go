// Package growth is what the products share in which Google's customers grow: Analytics, Search
// Console, Ads, Play, AdMob and AdSense. A company gives its agents a role in one of those by
// hand, or with an administrator's sign-in, and nothing there is a part of its Google Cloud.
//
// # One Google account for each agent
//
// An agent signs in to the first four as one service account in the company's identity project,
// cg-…, and never as the one that it has for Google Cloud. The first product that it is turned
// on for makes the account, and the others take it up ([Identity]). It is turned off once the
// agent is on at none of them, and deleted once none has it.
//
// NONE IS TAKEN FOR AN AGENT'S BY ITS NAME ALONE. It is one where the engine says that another
// product has the agent, or that a create of ours was never answered, and where the account also
// says of itself what we write there ([Mark]).
//
// # Which role it has
//
// Google holds an agent to the role that somebody gave it, and the engine to its level. The
// agent's own account reads what it reaches. What is missing there is what a person is asked for.
//
// # Every method of an API
//
// A product has its API as a table ([Operation]), with one tool that finds a method and three that
// call it, by what it does: read, change and administer ([Catalog]).
//
// A CHANGE IS JUDGED AS GOOGLE READS IT. Google takes a field by either of two spellings,
// updateMask or update_mask, and changes what a mask names. So a call that has a field in both is
// refused, and [Call.Changes] reads the fields by one of them, each as it is and as it will be.
// Where a mask names a map's key, the product reads its changes itself ([Call.Given]), and they
// are judged by the same table.
//
// WHERE ONE METHOD DOES MANY THINGS, as a mutate of Google Ads does, the table has the least and
// the most that a call of it can be ([Operation.Most]), and the product says what each one is
// ([Act.Class]). What spends needs its amount ([Act.Money]), which the engine holds to the limits
// that the company set.
//
// # A product that a person signs in to
//
// Google lets no service account into AdMob and AdSense. A person signs in there for the company,
// and the agents share that. Such a product has the table and its tools from here, and neither an
// [Identity] nor the company's reader ([Setup.NoReader]).
package growth
