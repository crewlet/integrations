package play

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	// asAdministrator is the company's kept value that somebody who manages users in Play Console
	// signs in for, and the auth that signs with it.
	asAdministrator = "administrator"

	// everything is what an Admin of an app may do with it, which is all.
	everything = "CAN_MANAGE_PERMISSIONS"
)

// ranks are the levels, least first.
var ranks = []string{"read", "operate", "administer"}

// permits are the permissions of the levels, as Google's API calls them for one app. One for a whole
// developer account has _GLOBAL behind it.
var permits = map[string]string{
	viewing:      "CAN_VIEW_NON_FINANCIAL_DATA",
	replying:     "CAN_REPLY_TO_REVIEWS",
	presence:     "CAN_MANAGE_PUBLIC_LISTING",
	onTests:      "CAN_MANAGE_TRACK_APKS",
	testers:      "CAN_MANAGE_TRACK_USERS",
	onProduction: "CAN_MANAGE_PUBLIC_APKS",
	financial:    "CAN_VIEW_FINANCIAL_DATA",
	orders:       "CAN_MANAGE_ORDERS",
}

// older are what the API called [viewing] before.
var older = []string{"CAN_ACCESS_APP", "CAN_SEE_ALL_APPS"}

// needs are the permissions of a level.
func needs(level string) []string {
	var out []string
	for _, name := range gives[level] {
		out = append(out, permits[name])
	}
	return out
}

// grant is what a user may do with one app.
type grant struct {
	Name string   `json:"name,omitempty"`
	App  string   `json:"packageName,omitempty"`
	May  []string `json:"appLevelPermissions"`
}

// user is one of a developer account in Play Console.
type user struct {
	Name    string   `json:"name"`
	Email   string   `json:"email"`
	State   string   `json:"accessState,omitempty"`
	Partial bool     `json:"partial,omitempty"` // it may do more than whoever asks is shown
	All     []string `json:"developerAccountPermissions,omitempty"`
	Grants  []grant  `json:"grants,omitempty"`
}

// expired reports whether a person let its access end, which no grant gives back.
func (u user) expired() bool {
	return u.State == "ACCESS_EXPIRED" || u.State == "INVITATION_EXPIRED"
}

// of is what it may do with an app by a grant for that app.
func (u user) of(app string) (grant, bool) {
	i := slices.IndexFunc(u.Grants, func(g grant) bool { return g.App == app })
	if i < 0 {
		return grant{}, false
	}
	return u.Grants[i], true
}

// bare reports whether it has nothing but these grants.
func (u user) bare(grants int) bool {
	return len(u.Grants) == grants && len(u.All) == 0 && !u.Partial
}

func usersIn(account string) string {
	return publisher + "/androidpublisher/v3/developers/" + url.PathEscape(account) + "/users"
}

// userOf is the user with this email in a developer account, and one without a name where there is
// none.
func userOf(ctx context.Context, c *http.Client, account, email string) (user, error) {
	query := url.Values{"pageSize": {"100"}}
	for {
		var page struct {
			Users []user `json:"users"`
			Next  string `json:"nextPageToken"`
		}
		if err := growth.Do(ctx, c, http.MethodGet, usersIn(account)+"?"+query.Encode(), nil, &page); err != nil {
			return user{}, err
		}
		for _, u := range page.Users {
			if strings.EqualFold(u.Email, email) {
				return u, nil
			}
		}
		if page.Next == "" {
			return user{}, nil
		}
		query.Set("pageToken", page.Next)
	}
}

// levels fills in the level that the agent's account comes to at the apps of its scope that it
// reaches, and at others that it has a grant for, which it may have had last.
//
// WHERE WHOEVER SIGNED IN SEES NO USERS an app stays without a level, as all of them are where
// nobody is signed in.
func levels(ctx context.Context, run *module.Run, q module.Question, m module.Member, out map[string]string) error {
	c, email := run.HTTP(asAdministrator), growth.Email(q, m.Agent)
	accounts := q.Company.List("developer_accounts")
	for _, account := range accounts {
		u, err := userOf(ctx, c, account, email)
		if growth.Unseen(err) || err == nil && u.expired() {
			continue
		}
		if err != nil {
			return err
		}
		for _, g := range u.Grants {
			if _, reached := out[g.App]; reached || !slices.Contains(m.Scope, g.App) {
				out[g.App] = comesTo(m.Level, g.May, u.All)
			}
		}
		if len(accounts) > 1 || len(u.All) == 0 {
			continue // which of several accounts has an app is known by a grant alone
		}
		for app, level := range out {
			if level == "" {
				out[app] = comesTo(m.Level, nil, u.All)
			}
		}
	}
	return nil
}

// plain are permissions as a grant for one app has them.
func plain(all []string) []string {
	var out []string
	for _, one := range all {
		if one = strings.TrimSuffix(one, "_GLOBAL"); slices.Contains(older, one) {
			one = permits[viewing]
		}
		out = append(out, one)
	}
	return out
}

// comesTo is the level of an account that may do own with an app and all with every app of the
// developer account. It is the agent's own level where they are what that needs.
//
// MORE THAN THE LEVEL IS SAID WHERE IT IS FOR THIS APP, since it can be taken away here. What is for
// every app can't be: somebody gave it for more than this one. A permission that no level has, such
// as to declare policies, makes no difference.
func comesTo(level string, own, all []string) string {
	own = plain(own)
	may := append(plain(all), own...)
	has := func(level string) bool {
		return slices.Contains(may, everything) || !slices.ContainsFunc(needs(level), func(one string) bool { return !slices.Contains(may, one) })
	}
	last := len(ranks) - 1
	for i := last; i > slices.Index(ranks, level); i-- {
		less := needs(ranks[i-1])
		if slices.ContainsFunc(needs(ranks[i]), func(one string) bool { return slices.Contains(own, one) && !slices.Contains(less, one) }) ||
			i == last && slices.Contains(own, everything) {
			return ranks[i]
		}
	}
	if has(level) {
		return level
	}
	for _, below := range slices.Backward(ranks) {
		if has(below) {
			return below
		}
	}
	return ranks[0] // whoever may do anything with an app sees it
}

// wanted is what a grant is to hold for a level: its permissions, and of what was there whatever
// makes nobody more than that level.
func wanted(level string, was []string) []string {
	last := ranks[len(ranks)-1]
	out, most := needs(level), needs(last)
	for _, one := range plain(was) {
		if !slices.Contains(most, one) && (one != everything || level == last) {
			out = append(out, one)
		}
	}
	return out
}

// Why Crewlet did not ask Google, or what Google's words don't say.
const (
	unnamed = "Crewlet does it by itself once the developer account is named in the settings of Google Play"
	nowhere = "The developer accounts that the company names don't have it"
	ended   = "Its access to Play Console has expired. Remove it there, and Crewlet invites it again"
)

// invite gives the agent's account what its level needs at these apps, and makes it a user of the
// developer account that has them.
//
// GOOGLE DOES NOT SAY WHICH ACCOUNT HAS AN APP, but that one has it not. So each account is asked in
// its turn for those that none before it had.
func invite(ctx context.Context, run *module.Run, q module.Question, m module.Member, entries []string) (growth.Left, error) {
	accounts := q.Company.List("developer_accounts")
	if len(entries) > 0 && len(accounts) == 0 {
		return growth.Left{Entries: entries, Why: unnamed, Barred: true}, nil
	}
	c, email := run.HTTP(asAdministrator), growth.Email(q, m.Agent)
	var out growth.Left
	for _, account := range accounts {
		if len(entries) == 0 {
			break
		}
		left, absent, err := inviteTo(ctx, c, account, email, m.Level, entries)
		if err != nil {
			return growth.Left{}, err
		}
		if out.Said == "" && out.Why == "" {
			out.Said, out.Why = left.Said, left.Why
		}
		out.Barred = out.Barred || left.Barred
		entries = slices.Concat(absent, left.Entries)
	}
	if len(entries) == 0 {
		return growth.Left{}, nil
	}
	out.Entries = entries
	if out.Said == "" && out.Why == "" {
		out.Why, out.Barred = nowhere, true
	}
	return out, nil
}

// inviteTo does it in one developer account. absent are the apps that this one does not have.
func inviteTo(ctx context.Context, c *http.Client, account, email, level string, apps []string) (left growth.Left, absent []string, err error) {
	at := usersIn(account) + "/" + url.PathEscape(email)
	name := "developers/" + account + "/users/" + email
	u, err := userOf(ctx, c, account, email)
	if err == nil && u.Name == "" {
		u = user{Name: name, Email: email}
		err = growth.Do(ctx, c, http.MethodPost, usersIn(account), u, nil)
	}
	switch {
	case err != nil:
		left, err = growth.Each(apps, func(string) error { return err })
		return left, nil, err
	case u.expired():
		return growth.Left{Entries: apps, Why: ended, Barred: true}, nil, nil
	}
	left, err = growth.Each(apps, func(app string) error {
		var no error
		switch g, there := u.of(app); {
		case !there:
			no = growth.Do(ctx, c, http.MethodPost, at+"/grants", grant{Name: name + "/grants/" + app, App: app, May: needs(level)}, nil)
		case comesTo(level, g.May, u.All) != level:
			no = growth.Do(ctx, c, http.MethodPatch, at+"/grants/"+url.PathEscape(app)+"?updateMask=appLevelPermissions", grant{Name: g.Name, App: app, May: wanted(level, g.May)}, nil)
		}
		if growth.Came(no, module.OutcomeGone) {
			absent = append(absent, app)
			return nil
		}
		return no
	})
	if err == nil && len(absent) == len(apps) && u.bare(0) {
		// A user who may do nothing there is of no use to anybody.
		err = growth.Do(context.WithoutCancel(ctx), c, http.MethodDelete, at, nil, nil)
	}
	return left, absent, err
}

// takeOut takes from the agent's account what it may do with these apps, and makes it a user no
// longer where that was all. What it may do with every app stays, since that is about more than these.
func takeOut(ctx context.Context, run *module.Run, q module.Question, m module.Member, entries []string) (growth.Left, error) {
	accounts := q.Company.List("developer_accounts")
	if len(entries) > 0 && len(accounts) == 0 {
		return growth.Left{Entries: entries, Why: unnamed, Barred: true}, nil
	}
	c, email := run.HTTP(asAdministrator), growth.Email(q, m.Agent)
	var out, unread growth.Left
	for _, account := range accounts {
		if len(entries) == 0 {
			break
		}
		u, err := userOf(ctx, c, account, email)
		if err != nil {
			unseen, down := growth.Each(entries, func(string) error { return err })
			if down != nil {
				return growth.Left{}, down
			}
			unread = growth.Left{Entries: unseen.Entries, Said: cmp.Or(unread.Said, unseen.Said), Barred: unread.Barred || unseen.Barred}
			continue
		}
		var here []string
		for _, g := range u.Grants {
			if slices.Contains(entries, g.App) {
				here = append(here, g.App)
			}
		}
		if u.Name == "" || len(here) == 0 && !u.bare(0) {
			continue
		}
		left, err := takeFrom(ctx, c, usersIn(account)+"/"+url.PathEscape(email), here, u.bare(len(here)))
		if err != nil {
			return growth.Left{}, err
		}
		out = growth.Left{Entries: append(out.Entries, left.Entries...), Said: cmp.Or(out.Said, left.Said), Barred: out.Barred || left.Barred}
		entries = slices.DeleteFunc(slices.Clone(entries), func(app string) bool { return slices.Contains(here, app) })
	}
	if len(unread.Entries) > 0 {
		// Where these are is not known, since not every account shows its users.
		out = growth.Left{Entries: append(out.Entries, entries...), Said: cmp.Or(out.Said, unread.Said), Barred: out.Barred || unread.Barred}
	}
	return out, nil
}

// takeFrom ends the grants of a user for these apps, and the user where it has no others.
func takeFrom(ctx context.Context, c *http.Client, at string, apps []string, all bool) (growth.Left, error) {
	end := func(at string) error {
		err := growth.Do(ctx, c, http.MethodDelete, at, nil, nil)
		if growth.Came(err, module.OutcomeGone) {
			return nil // somebody was quicker
		}
		return err
	}
	if all {
		err := end(at)
		if len(apps) == 0 {
			return growth.Left{}, err
		}
		return growth.Each(apps, func(string) error { return err })
	}
	return growth.Each(apps, func(app string) error { return end(at + "/grants/" + url.PathEscape(app)) })
}
