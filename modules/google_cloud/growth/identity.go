package growth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	iam     = "https://iam.googleapis.com/v1/projects/"
	console = "https://console.cloud.google.com/iam-admin/serviceaccounts?project="

	// provisioner is the auth of every product that signs as the account which the module makes
	// and turns off agents' accounts with.
	provisioner = "provisioner"

	// issuer is the role with which one account has Google issue a token of another.
	issuer = "roles/iam.serviceAccountTokenCreator"

	// settles is how long Google takes until what was changed about an account holds everywhere.
	settles = 3 * time.Minute
)

// Mark is what an agent's account says of itself at Google. The setup script stops at one that
// does not say it.
func Mark(handle string) string { return "Made by Crewlet for its agent " + handle + "." }

// Email is the address of an agent's account for these products.
func Email(q module.Question, a module.Agent) string { return own(q, "cg-"+a.Short) }

// own is the address of an account in the identity project.
func own(q module.Question, name string) string {
	return name + "@" + q.Base.Text("identity_project") + ".iam.gserviceaccount.com"
}

// Identity is a product's half of an agent's account: what the agent has there, and what a person
// does to give it that.
type Identity struct {
	// At is what the product is called.
	At string

	// Reaches is what the agent's own account finds of its scope: for each entry that it
	// reaches, the level that its role there comes to, and an empty one where Google does not
	// show the role. run signs as the agent.
	Reaches func(ctx context.Context, run *module.Run, q module.Question, m module.Member) (map[string]string, error)

	// Asks is what a person does so that the account with this email has the agent's level at
	// these entries.
	Asks func(email string, m module.Member, entries []string) module.Waits
}

// serviceAccount is one as Google has it.
type serviceAccount struct {
	ID          string `json:"uniqueId"`
	Email       string `json:"email"`
	Description string `json:"description"`
	Disabled    bool   `json:"disabled"`
}

// accounts are where a project's service accounts are.
func accounts(q module.Question) string {
	return iam + url.PathEscape(q.Base.Text("identity_project")) + "/serviceAccounts"
}

// find reads an account by its email or its ID.
func find(ctx context.Context, c *http.Client, q module.Question, by string) (serviceAccount, bool, error) {
	var a serviceAccount
	err := Do(ctx, c, http.MethodGet, accounts(q)+"/"+url.PathEscape(by), nil, &a)
	if Came(err, module.OutcomeGone) {
		return a, false, nil
	}
	return a, err == nil, err
}

// refused is err as a person is told it, where it is the module's own account that Google lets
// nothing do.
func refused(q module.Question, err error) error {
	if Came(err, module.OutcomeRefused) || Came(err, module.OutcomeForbidden) {
		f, _ := errors.AsType[*Fault](err)
		return &module.Refused{Said: "Google does not let Crewlet look after agents' accounts" + colon(f.Said),
			Remedy: "Run Google Cloud's setup script again, which gives crewlet-provisioner its roles",
			URL:    console + url.QueryEscape(q.Base.Text("identity_project"))}
	}
	return err
}

// others are the products beside this one, where the agent has the same account. The module
// itself is Google Cloud, where it has another.
func others(q module.Question, m module.Member) []module.Beside {
	return slices.DeleteFunc(slices.Clone(m.Beside), func(b module.Beside) bool { return b.Name == q.Module.Name })
}

func onAt(all []module.Beside) bool {
	return slices.ContainsFunc(all, func(b module.Beside) bool { return b.On })
}

// Accounts reads each agent's account and what it reaches.
//
// AN ACCOUNT WHOSE ID THE ENGINE DOES NOT KEEP IS NONE YET, though another product may have made
// it: the create that follows takes that one up ([Identity.create]).
func (i Identity) Accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
		id := m.Settings.Text("account_id")
		if id == "" {
			return module.Account{}, nil
		}
		a, there, err := find(ctx, run.HTTP(provisioner), q.Question, id)
		if err != nil || !there {
			return module.Account{}, refused(q.Question, err)
		}
		out := module.Account{There: true, On: !a.Disabled, ID: a.ID, Name: a.Email, Also: []string{a.Email}}
		switch {
		case !m.On && onAt(others(q.Question, m)):
			// The account is on for another product, and this one has the engine issue it no
			// token. So the agent is off here, and there is nothing to turn off.
			out.On = false
			return out, nil
		case !m.On || a.Disabled:
			return out, nil
		}
		has, err := i.Reaches(ctx, run, q.Question, m)
		if Came(err, module.OutcomeRefused) {
			// Google issues the agent no token. The change of its scope that follows sees to
			// that first.
			out.Access = module.Access{Level: m.Level}
			return out, nil
		}
		if err != nil {
			return module.Account{}, i.reading(err)
		}
		out.Access = i.access(m, has)
		return out, nil
	}), nil
}

// reading is err as a person is told it, where the product says no to what the agent looks at.
func (i Identity) reading(err error) error {
	if f, is := errors.AsType[*Fault](err); is && f.Outcome == module.OutcomeForbidden {
		if slices.Contains(f.Reasons, "SERVICE_DISABLED") || slices.Contains(f.Reasons, "accessNotConfigured") {
			return &module.Refused{Said: "The API of " + i.At + " is off in the identity project.",
				Remedy: "Press Test on this page, which turns it on, and wait a few minutes"}
		}
	}
	return err
}

// access is what the agent has: the entries of its scope that it reaches, and the least level
// that it has at one of them.
//
// Where Google does not show the role, it is the one that a person was last asked for. Then a new
// level is a change that somebody hears of.
func (i Identity) access(m module.Member, has map[string]string) module.Access {
	out := module.Access{Level: m.Level}
	if hidden(m, has) && m.Applied != nil && m.Applied.Level != "" {
		out.Level = m.Applied.Level
	}
	for _, entry := range m.Scope {
		level, reached := has[entry]
		if !reached {
			continue
		}
		out.Scope = append(out.Scope, entry)
		if level != "" && level != m.Level {
			out.Level = level
		}
	}
	return out
}

// hidden reports whether Google leaves out which role the agent has at one of its entries.
func hidden(m module.Member, has map[string]string) bool {
	return slices.ContainsFunc(m.Scope, func(entry string) bool { level, reached := has[entry]; return reached && level == "" })
}

// missing are the entries at which the agent does not have its level.
func missing(m module.Member, has map[string]string) []string {
	var out []string
	for _, entry := range m.Scope {
		if level, reached := has[entry]; !reached || level != "" && level != m.Level {
			out = append(out, entry)
		}
	}
	return out
}

// Change makes one step of a change to an agent's account.
//
//	create                three: the account, its token, and what a person gives it
//	enable                two: the account, and what a person gives it
//	level, scope          one: what a person gives it
//	disable, remove       one
func (i Identity) Change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	c, m := run.HTTP(provisioner), q.Agent
	id := q.AccountID()
	beside := others(q.Question, m)
	at := accounts(q.Question) + "/" + url.PathEscape(id)
	switch step := fmt.Sprint(q.Change, " ", q.Step); step {
	case "create 0":
		return i.create(ctx, run, q)
	case "create 1":
		return i.issues(ctx, c, q.Question, at)
	case "create 2", "enable 1", "level 0", "scope 0":
		return i.given(ctx, run, q, at)
	case "enable 0":
		err := Do(ctx, c, http.MethodPost, at+":enable", map[string]any{}, nil)
		return module.ChangeAnswer{Settles: settles}, refused(q.Question, err)
	case "disable 0":
		if onAt(beside) {
			return module.ChangeAnswer{Off: true, Did: "Left its Google account on, which it still needs for " + names(beside, true)}, nil
		}
		err := Do(ctx, c, http.MethodPost, at+":disable", map[string]any{}, nil)
		if Came(err, module.OutcomeGone) {
			return module.ChangeAnswer{Gone: true}, nil
		}
		return module.ChangeAnswer{Off: true, Settles: settles}, refused(q.Question, err)
	case "remove 0":
		if len(beside) > 0 {
			return module.ChangeAnswer{Gone: true, Did: "Left its Google account, which it still has for " + names(beside, false)}, nil
		}
		err := Do(ctx, c, http.MethodDelete, at, nil, nil)
		if err != nil && !Came(err, module.OutcomeGone) {
			return module.ChangeAnswer{}, refused(q.Question, err)
		}
		return module.ChangeAnswer{Gone: true}, nil
	default:
		return module.ChangeAnswer{}, fmt.Errorf("this module knows no step %s", step)
	}
}

// names are the other products as people call them, or those alone where the agent is on.
func names(all []module.Beside, on bool) string {
	var out []string
	for _, b := range all {
		if b.On || !on {
			out = append(out, strings.ReplaceAll(b.Name, "_", " "))
		}
	}
	return strings.Join(out, ", ")
}

// create makes the agent's account, or takes up the one that another product made, or that a
// create before this one did.
//
// ITS ID IS WHAT IS KEPT AND SIGNED WITH. Somebody who deletes the account and makes another one
// of that name has then made nobody's.
func (i Identity) create(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	c, m, email := run.HTTP(provisioner), q.Agent, Email(q.Question, q.Agent.Agent)
	keep, kept := module.Keep(ctx, "agent.account_id", "uniqueId")
	ours := func(a serviceAccount) bool {
		return a.Description == Mark(m.Handle) && (len(others(q.Question, m)) > 0 || !m.Tried.IsZero())
	}
	a, there, err := find(ctx, c, q.Question, email)
	switch {
	case err != nil:
		return module.ChangeAnswer{}, refused(q.Question, err)
	case there && !ours(a):
		return module.ChangeAnswer{}, &module.Refused{Said: "The identity project already has an account " + email + ", which Crewlet did not make for this agent.",
			Remedy: "Delete it if nobody uses it. The next sync then makes a new one", URL: console + url.QueryEscape(q.Base.Text("identity_project"))}
	case there:
		if a, there, err = find(keep, c, q.Question, email); err == nil && !there {
			err = errors.New("the account went away as it was read")
		}
		if err == nil && a.Disabled {
			err = Do(ctx, c, http.MethodPost, accounts(q.Question)+"/"+url.PathEscape(a.ID)+":enable", map[string]any{}, nil)
		}
	default:
		err = Do(keep, c, http.MethodPost, accounts(q.Question), map[string]any{
			"accountId":      strings.Split(email, "@")[0],
			"serviceAccount": map[string]any{"displayName": Line("Crewlet "+m.Handle, 100), "description": Mark(m.Handle)},
		}, &a)
	}
	if err = cmp.Or(err, kept.Err()); err != nil {
		return module.ChangeAnswer{}, refused(q.Question, err)
	}
	return module.ChangeAnswer{ID: a.ID, Name: a.Email, Also: []string{a.Email}, Settles: settles}, nil
}

// policy is who may do what with an account. What is not read here goes back as it came.
type policy map[string]any

// issues lets the module have Google issue tokens of this one account, and reports whether
// that is new.
func issues(ctx context.Context, c *http.Client, q module.Question, at string) (bool, error) {
	who := "serviceAccount:" + own(q, "crewlet-provisioner")
	var p policy
	err := Do(ctx, c, http.MethodPost, at+":getIamPolicy", map[string]any{"options": map[string]any{"requestedPolicyVersion": 3}}, &p)
	if err != nil || p.has(who) {
		return false, err
	}
	if p == nil {
		p = policy{}
	}
	bindings, _ := p["bindings"].([]any)
	p["bindings"] = append(bindings, map[string]any{"role": issuer, "members": []any{who}})
	// The etag goes back with the rest, so what somebody else changes meanwhile is not lost.
	err = Do(ctx, c, http.MethodPost, at+":setIamPolicy", map[string]any{"policy": p}, nil)
	return err == nil, err
}

// issues is the step that does it for an agent's account.
func (i Identity) issues(ctx context.Context, c *http.Client, q module.Question, at string) (module.ChangeAnswer, error) {
	done, err := issues(ctx, c, q, at)
	switch {
	case Came(err, module.OutcomeGone):
		return module.ChangeAnswer{Settles: settles, Did: "Waited for Google to know the new account. The next sync gives it the rest"}, nil
	case err != nil || !done:
		return module.ChangeAnswer{}, refused(q, err)
	}
	return module.ChangeAnswer{Settles: settles}, nil
}

// has reports whether who may issue tokens, always and not on a condition.
func (p policy) has(who string) bool {
	bindings, _ := p["bindings"].([]any)
	return slices.ContainsFunc(bindings, func(b any) bool {
		of, _ := b.(map[string]any)
		members, _ := of["members"].([]any)
		return of["role"] == issuer && of["condition"] == nil && slices.Contains(members, any(who))
	})
}

// given looks whether a person has given the account all that the agent is to have, and says
// what is missing. A new account can sign in only once Google knows it everywhere, and nobody
// has given it anything, so a person is asked for all of it meanwhile.
func (i Identity) given(ctx context.Context, run *module.Run, q module.ChangeQuestion, at string) (module.ChangeAnswer, error) {
	m := q.Agent
	has, err := i.Reaches(ctx, run, q.Question, m)
	if Came(err, module.OutcomeRefused) {
		answer, failed := i.issues(ctx, run.HTTP(provisioner), q.Question, at)
		if failed != nil || q.Change != "create" {
			return answer, failed
		}
	} else if err != nil {
		return module.ChangeAnswer{}, i.reading(err)
	}
	lacks := missing(m, has)
	switch {
	case len(lacks) > 0:
	case q.Change == "level" && hidden(m, has):
		return module.ChangeAnswer{Did: i.Asks(Email(q.Question, m.Agent), m, m.Scope).For +
			", if nobody has yet. Google does not show Crewlet the role, so this can't wait for it"}, nil
	default:
		return module.ChangeAnswer{}, nil
	}
	waits := i.Asks(Email(q.Question, m.Agent), m, lacks)
	return module.ChangeAnswer{Waits: &waits}, nil
}
