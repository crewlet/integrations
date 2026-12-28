package moduletest_test

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// either is a module whose agents work as the company or have an account of their own.
const either = `format: 1
name: shop
version: 0.1.0
title: Acme Shop
summary: What is on sale.
category: work
hosts: [api.shop.example.com]
program: {protocol: 1}
company:
  settings: {key: {kind: secret, label: Key}}
agent:
  settings: {desk: {kind: text, label: Desk}}
  keeps: {token: {label: Token, secret: true, by: program}}
  access: {by: program, company: default}
auth:
  company: {headers: {Authorization: "Bearer {company.key}"}}
  agent: {headers: {Authorization: "Bearer {agent.token}"}}
tools:
  list: {about: List what is on sale., by: program, writes: false}
  sell: {about: Put something on sale., by: program, asks: {for: public}}
`

// eithers is an engine with that module, whose program signs as sign says or else as whom
// the question is for, and what it and the vendor were told.
func eithers(t *testing.T, definition, sign string) (engine *moduletest.Engine, heard *[]string) {
	t.Helper()
	at := filepath.Join(t.TempDir(), "module.yaml")
	if err := os.WriteFile(at, []byte(definition), 0o600); err != nil {
		t.Fatal(err)
	}
	heard = new([]string)
	as := func(c module.Caller) string {
		*heard = append(*heard, fmt.Sprintf("%s is %q with %d", c.Handle, c.As, len(c.Settings)))
		return cmp.Or(sign, map[module.As]string{module.AsCompany: "company"}[c.As], "agent")
	}
	p := module.Program{
		Accounts: func(_ context.Context, _ *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
			all := module.AccountsAnswer{Agents: map[string]module.Account{}}
			for _, a := range q.Agents {
				*heard = append(*heard, fmt.Sprintf("%s on: %t", a.Handle, a.On))
				all.Agents[a.Handle] = module.Account{There: a.Account != nil, On: a.On, ID: "u-1", Name: "ada"}
			}
			return all, nil
		},
		Options: func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
			return module.OptionsAnswer{Own: &module.Closed{Why: "The shop reviews\nthe app first."}}, nil
		},
		Change: func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{}, nil
		},
		Knowledge: bound(module.Knowledge{Search: func(_ context.Context, _ *module.Run, q module.KnowledgeSearchQuestion) ([]module.FoundPage, error) {
			whose := "the company's"
			if q.Agent != nil {
				whose = q.Agent.Handle
			}
			*heard = append(*heard, whose)
			return nil, nil
		}}).Knowledge,
		Tools: map[string]module.Tool{"list": func(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+"sales", nil)
			if err != nil {
				return nil, err
			}
			got, err := run.HTTP(as(q.Agent)).Do(req)
			if err != nil {
				return nil, err
			}
			return got.Status, got.Body.Close()
		}},
		Plans: map[string]module.Plan{"sell": func(_ context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
			w := write("", http.MethodPost, "sales", `{}`)
			w.As = as(q.Agent)
			return module.PlanAnswer{Class: module.ClassPublic, To: "put a mug on sale",
				Changes: []module.PlanChange{{About: "Mug", To: "sell it"}}, Writes: []module.PlanWrite{w}}, nil
		}},
	}
	if strings.Contains(definition, "access: {by: program}") {
		p.Options = nil // there is nothing to choose from
	}
	if !strings.Contains(definition, "jobs:") {
		p.Knowledge = module.Knowledge{}
	}
	engine = moduletest.New(t, at, p, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		*heard = append(*heard, r.Method+" "+r.Header.Get("Authorization"))
	}))
	engine.Given = module.Values{"key": "the-companys"}
	return engine, heard
}

// hasOwn is an agent with an account of its own on record.
func hasOwn(as module.As) *moduletest.Agent {
	return &moduletest.Agent{As: as, Given: module.Values{"desk": "d-1", "token": "adas-own"}, Account: &module.Known{ID: "u-1", Name: "ada"}}
}

// WHOM A CALL IS FOR DECIDES WHAT SIGNS IT: the company's for an agent that works as the
// company, whatever is still kept for it, and its own for one that has an account.
func TestACallIsSignedAsWhomItIsFor(t *testing.T) {
	allowed := strings.Replace(either, "company: default", "company: allowed", 1)
	unsaid := strings.Replace(either, ", company: default", "", 1)
	for name, c := range map[string]struct {
		definition string
		as         module.As
		heard, by  string
	}{
		"nobody chose, and it is the company": {either, "", `ada is "company" with 1`, "the-companys"},
		"nobody chose, and it is its own":     {allowed, "", `ada is "own" with 2`, "adas-own"},
		"its own":                             {either, module.AsOwn, `ada is "own" with 2`, "adas-own"},
		"the company's":                       {allowed, module.AsCompany, `ada is "company" with 1`, "the-companys"},
		"no choice":                           {unsaid, "", `ada is "" with 2`, "adas-own"},
	} {
		t.Run(name, func(t *testing.T) {
			engine, heard := eithers(t, c.definition, "")
			engine.Agents["ada"] = hasOwn(c.as)
			if _, err := engine.Tool("ada", "list", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := engine.Allow("ada", "sell", nil); err != nil {
				t.Fatal(err)
			}
			if want := []string{c.heard, "GET Bearer " + c.by, c.heard, c.heard, "POST Bearer " + c.by}; !slices.Equal(*heard, want) {
				t.Errorf("it heard %q, want %q", *heard, want)
			}
		})
	}
}

// THE ENGINE TAKES NEITHER FOR THE OTHER: nothing goes out with an agent's own for one that
// works as the company, and an agent whose own account isn't there makes no call at all.
func TestNeitherIsTakenForTheOther(t *testing.T) {
	engine, heard := eithers(t, either, "agent")
	engine.Agents["ada"] = hasOwn(module.AsCompany)
	if _, err := engine.Tool("ada", "list", nil); err == nil || slices.ContainsFunc(*heard, func(s string) bool { return strings.HasPrefix(s, "GET") }) {
		t.Errorf("signed with the agent's own, it went out: %q, %v", *heard, err)
	}
	if _, err := engine.Plan("ada", "sell", nil); err == nil {
		t.Error("a write that signs with the agent's own is taken")
	}
	noAccount, noToken := hasOwn(module.AsOwn), hasOwn(module.AsOwn)
	noAccount.Account = nil
	delete(noToken.Given, "token")
	for what, a := range map[string]*moduletest.Agent{"account": noAccount, "token": noToken} {
		engine, heard := eithers(t, either, "company")
		engine.Agents["ada"] = a
		if _, err := engine.Tool("ada", "list", nil); err == nil || !strings.Contains(err.Error(), "isn't there yet") || len(*heard) > 0 {
			t.Errorf("without its %s it called: %q, %v", what, *heard, err)
		}
	}
	engine, _ = eithers(t, strings.Replace(either, ", company: default", "", 1), "company")
	engine.Agents["ada"] = hasOwn(module.AsCompany)
	if _, err := engine.Tool("ada", "list", nil); err == nil || !strings.Contains(err.Error(), "leaves the choice") {
		t.Errorf("without a choice in the definition: %v", err)
	}
}

// FOR ITS ACCOUNT, AN AGENT THAT WORKS AS THE COMPANY IS ONE THAT IS OFF, and nobody asks
// about one that never had any. Its calls wait for no answer that is for an account.
func TestAnAgentOnTheCompanysAccountIsOff(t *testing.T) {
	engine, heard := eithers(t, either, "")
	engine.Agents["ada"], engine.Agents["bo"], engine.Agents["cy"] = hasOwn(module.AsCompany), &moduletest.Agent{}, hasOwn(module.AsOwn)
	if _, err := engine.Accounts(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ada on: false", "cy on: true"}; !slices.Equal(*heard, want) {
		t.Errorf("it is asked about %q, want %q", *heard, want)
	}
	if _, err := engine.Tool("bo", "list", nil); err != nil {
		t.Errorf("a call waits for what only an account of its own needs: %v", err)
	}
}

// WHY NO ACCOUNT CAN BE MADE NOW is an answer only where the company has the choice.
func TestTheProgramSaysThatItCanMakeNone(t *testing.T) {
	engine, _ := eithers(t, either, "")
	if got, err := engine.Options(); err != nil || got.Own == nil || got.Own.Why != "The shop reviews the app first." {
		t.Errorf("it answers %+v, %v", got.Own, err)
	}
	engine, _ = eithers(t, strings.Replace(either, "company: default", "scope: {label: Shops, one: shop, empty: all}", 1), "")
	if _, err := engine.Options(); err == nil || !strings.Contains(err.Error(), "leaves no choice") {
		t.Errorf("without a choice it is taken: %v", err)
	}
	for _, not := range []string{"{by: program, company: sometimes}", "{company: default}"} {
		at := filepath.Join(t.TempDir(), "module.yaml")
		if err := os.WriteFile(at, []byte(strings.Replace(either, "{by: program, company: default}", not, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		failed := make(chan string, 1)
		go func() {
			defer close(failed)
			moduletest.New(&fatal{TB: t, said: failed}, at, module.Program{}, nil)
		}()
		if why := <-failed; !strings.Contains(why, "agent.access.company") {
			t.Errorf("%s is taken: %q", not, why)
		}
	}
}

// TestAWikiIsSearchedForWhoHasNoAccountThere as the company, in the spaces that it named: what the
// company's account can read is not for every agent.
func TestAWikiIsSearchedForWhoHasNoAccountThere(t *testing.T) {
	engine, heard := eithers(t, either+"jobs: {knowledge: {by: program}}\n", "")
	for name, c := range map[string]struct {
		agent *moduletest.Agent
		want  string
	}{
		"nobody chose":           {hasOwn(""), "the company's"},
		"its own":                {hasOwn(module.AsOwn), "ada"},
		"its own, not there yet": {&moduletest.Agent{As: module.AsOwn, Given: module.Values{"desk": "d-1"}}, "the company's"},
	} {
		*heard, engine.Agents["ada"] = nil, c.agent
		if _, err := engine.SearchPages("ada", "deploying", "ENG"); err != nil || !slices.Equal(*heard, []string{c.want}) {
			t.Errorf("%s: searched as %q, %v, want %q", name, *heard, err, c.want)
		}
		if _, err := engine.SearchPages("ada", "deploying"); (err == nil) != (c.want == "ada") {
			t.Errorf("%s: everywhere: %v", name, err)
		}
	}
}
