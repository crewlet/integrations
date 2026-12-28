package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

// The tokens by what each is for. Each name is also that of the definition's auth that signs with
// it.
const (
	readToken    = "read"
	operateToken = "operate"
	adminToken   = "admin"

	// makerToken is an Admin system user's. It makes the agents' own system users, and no call of
	// an agent's is made with it.
	makerToken = "maker"

	// agentToken is that of an agent's own system user.
	agentToken = "agent"
)

// inWords is a token in words for people.
func inWords(name string) string {
	switch name {
	case makerToken:
		return "admin system user's token"
	case agentToken:
		return "agent's own token"
	}
	return name + " token"
}

// tokenNames are those of the company's one system user, which the agents share.
var tokenNames = []string{readToken, operateToken, adminToken}

// token is what Meta says of one.
type token struct {
	Valid  bool      `json:"valid"`
	Type   string    `json:"type"`
	App    string    `json:"app"`
	User   string    `json:"user"`
	Scopes []string  `json:"scopes"`
	Ends   time.Time `json:"ends,omitzero"`
	Why    int       `json:"why,omitempty"` // Meta's subcode, where it is not valid
	Read   time.Time `json:"read"`
}

// tokenFor is how long what Meta said of a token is good for. A person changes its permissions by
// making another, and the memory is gone with the one before.
const tokenFor = 10 * time.Minute

// token asks Meta what a token may do. again asks anew.
func (a *api) token(ctx context.Context, name string, again bool) (token, error) {
	key := "token/" + name
	if name == agentToken {
		key = a.of(key)
	}
	return a.tokens.do(name, func() (token, error) {
		var kept token
		if !again {
			if there, err := a.run.Recall(ctx, key, &kept); err == nil && there && a.now.Sub(kept.Read) < tokenFor {
				return kept, nil
			}
		}
		var answer struct {
			Data struct {
				App     string   `json:"app_id"`
				Type    string   `json:"type"`
				Valid   bool     `json:"is_valid"`
				Expires int64    `json:"expires_at"`
				Scopes  []string `json:"scopes"`
				User    string   `json:"user_id"`
				Error   struct {
					Subcode int `json:"subcode"`
				} `json:"error"`
			} `json:"data"`
		}
		if err := a.into(ctx, "about_"+name, http.MethodGet, at("debug_token"), nil, &answer); err != nil {
			return token{}, err
		}
		of := answer.Data
		kept = token{Valid: of.Valid, Type: of.Type, App: of.App, User: of.User, Scopes: of.Scopes, Why: of.Error.Subcode, Read: a.now}
		if of.Expires > 0 {
			kept.Ends = time.Unix(of.Expires, 0).UTC()
		}
		a.remember(ctx, key, kept)
		return kept, nil
	})
}

// covers reports whether scopes have all that is needed. Whoever may manage ads may read them.
func covers(scopes, need []string) bool { return len(lacks(scopes, need)) == 0 }

func lacks(scopes, need []string) (out []string) {
	for _, n := range need {
		if !slices.Contains(scopes, n) && (n != "ads_read" || !slices.Contains(scopes, "ads_management")) {
			out = append(out, n)
		}
	}
	return out
}

// readOnly are the permissions that change nothing.
var readOnly = []string{
	"ads_read", "pages_show_list", "pages_read_engagement", "pages_read_user_content", "instagram_basic",
	"instagram_branded_content_ads_brand", "leads_retrieval", "read_audience_network_insights", "public_profile", "read_insights",
	"attribution_read", "instagram_manage_insights",
}

// known are all that an operation takes, beside those that change nothing.
func known(permission string) bool {
	return slices.Contains(readOnly, permission) || slices.ContainsFunc(meta.Operations(), func(o meta.Operation) bool {
		return slices.Contains(o.Permissions, permission)
	})
}

// wrong is why the token is not one to work with, and empty where it is.
func (t token) wrong(name, app string) string {
	of := "The " + inWords(name) + " "
	var other, writes []string
	for _, s := range t.Scopes {
		if !known(s) {
			other = append(other, s)
		} else if !slices.Contains(readOnly, s) {
			writes = append(writes, s)
		}
	}
	switch {
	case !t.Valid && t.Why == 463:
		return of + "has expired."
	case !t.Valid && t.Why == 458:
		return of + "is of an app that was taken from the system user."
	case !t.Valid:
		return of + "is not valid any more."
	case t.App != app:
		return of + "was made for another app than " + app + "."
	case t.Type == "PAGE" || t.Type == "APP":
		return of + "is one of a Page or an app, and not of a system user."
	case len(other) > 0:
		return of + "may do what no ad needs: " + strings.Join(other, ", ") + "."
	case name == readToken && len(writes) > 0:
		return of + "may change something: " + strings.Join(writes, ", ") + "."
	case name == readToken && !covers(t.Scopes, []string{"ads_read"}):
		return of + "lacks the permission ads_read."
	case name == operateToken && !slices.Contains(t.Scopes, "ads_management"):
		return of + "lacks the permission ads_management."
	case name == operateToken && slices.Contains(t.Scopes, "business_management"):
		return of + "may change the business portfolio, with business_management. Only the admin token has that."
	case (name == adminToken || name == makerToken) && !slices.Contains(t.Scopes, "business_management"):
		return of + "lacks the permission business_management."
	}
	return ""
}

// as is the token that may do the least and still covers a call. ONLY WHAT AN ADMINISTRATOR
// ALLOWS IS MADE WITH THE ADMIN TOKEN, and never a read. An agent with a system user of its own has
// one token for all, which its level alone was made with, and never one of the company's.
func (a *api) as(ctx context.Context, class meta.Class, need []string) (string, error) {
	if a.agent != "" {
		return a.asItself(ctx, need)
	}
	names := []string{operateToken}
	switch class {
	case meta.Read:
		names = []string{readToken, operateToken}
	case meta.Admin:
		names = []string{operateToken, adminToken}
	}
	var why []string
	for _, name := range names {
		if !a.has.Has(name + "_token") {
			continue
		}
		t, err := a.token(ctx, name, false)
		if err != nil {
			return "", err
		}
		no := t.wrong(name, a.has.Text("app_id"))
		if missing := lacks(t.Scopes, need); no == "" && len(missing) > 0 {
			no = "The " + name + " token lacks the permission " + strings.Join(missing, " and ") + "."
		}
		if no == "" {
			return name, nil
		}
		why = append(why, no)
	}
	if len(why) == 0 {
		return "", &module.Refused{Said: "The company gave Meta Ads no operate token, so agents only read.",
			Remedy: "Ask a person to make one with ads_management, and to paste it in the connection's settings", URL: home}
	}
	if class != meta.Admin && slices.Contains(need, "business_management") {
		why = append(why, "Only an account change that an administrator allows is made with the admin token. A person reads this in Business Settings.")
	}
	return "", &module.Refused{Said: strings.Join(why, " "),
		Remedy: "Ask a person to make a token for the system user that has what is missing, and to paste it in the connection's settings", URL: home}
}
