package moduletest_test

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

type held = map[string]module.PermissionLevel

// hub is a program that gives each agent an app, whose owner let it have allows at most.
func hub(t *testing.T, allows held, apps map[string]held) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "testdata/hub.yaml", module.Program{
		Company: func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
			return module.CompanyAnswer{}, nil
		},
		Options: func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
			return module.OptionsAnswer{Permissions: []module.PermissionOffer{{Value: "workflows", Closed: &module.Closed{Why: "The plan has none"}}}}, nil
		},
		Accounts: func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
			return module.EachAgent(ctx, run, q.Agents, func(_ context.Context, _ *module.Run, m module.Member) (module.Account, error) {
				has := held{}
				for key, level := range apps[m.Handle] {
					if lower := level.Lower(allows[key]); lower != "" {
						has[key] = lower
					}
				}
				return module.Account{There: true, On: true, ID: "app-" + m.Handle, Access: module.Access{Permissions: has}, Ceiling: maps.Clone(allows)}, nil
			}), nil
		},
		Change: func(_ context.Context, _ *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
			apps[q.Agent.Handle] = q.Agent.Permissions
			return module.ChangeAnswer{}, nil
		},
	}, nil)
	engine.Given["key"] = "owner-key"
	return engine
}

// AN AGENT HAS OF EACH PERMISSION WHAT WAS WANTED AND GIVEN, a level's change changes
// them, and what the vendor has beside the definition's is passed over.
func TestAnAgentIsGivenPermissionsOneByOne(t *testing.T) {
	apps := map[string]held{}
	engine := hub(t, held{"contents": module.Read, "issues": module.Write, "pages": module.Write}, apps)
	ada := &moduletest.Agent{Account: &module.Known{ID: "app-ada"}, Access: module.Access{
		Permissions: held{"contents": module.Write, "issues": module.Read}}}
	engine.Agents["ada"] = ada
	if _, err := engine.Change("ada", "level"); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(apps["ada"], ada.Permissions) || ada.Applied == nil || !maps.Equal(ada.Applied.Permissions, ada.Permissions) {
		t.Errorf("the program was asked for %v, and %+v is on record", apps["ada"], ada.Applied)
	}
	all, err := engine.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	got := all["ada"]
	if want := (held{"contents": module.Read, "issues": module.Read}); !maps.Equal(got.Permissions, want) || got.Failed != "" {
		t.Errorf("it has %v (%s), want %v", got.Permissions, got.Failed, want)
	}
	if want := (held{"contents": module.Read, "issues": module.Write}); !maps.Equal(got.Ceiling, want) {
		t.Errorf("its app may have %v, want %v", got.Ceiling, want)
	}
	if o, err := engine.Options(); err != nil || len(o.Permissions) != 1 {
		t.Errorf("what can't be given is %+v, %v", o.Permissions, err)
	}
}

// WHAT THE ENGINE REFUSES, of the company's document and of an account, the kit refuses.
func TestPermissionsAreHeldToTheDefinition(t *testing.T) {
	for want, wants := range map[string]held{
		`has the permission "pages", and the definition has no such one`:    {"pages": module.Read},
		`has the permission "issues" at "admin"`:                            {"issues": "admin"},
		`has the permission "workflows" at "read"`:                          {"workflows": module.Read, "contents": module.Write},
		`has the permission "workflows", which needs "contents" at "write"`: {"workflows": module.Write, "contents": module.Read},
	} {
		engine := hub(t, held{"contents": module.Write}, map[string]held{})
		engine.Agents["ada"] = &moduletest.Agent{Account: &module.Known{ID: "app-ada"}, Access: module.Access{Permissions: wants}}
		if _, err := engine.Accounts(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a company that wants %v: %v, want %q", wants, err, want)
		}
	}
	for want, says := range map[string]struct{ has, allows held }{
		`has the permission "issues" at "admin"`: {held{"issues": "admin"}, held{"issues": module.Write}},
		`is registered with "issues" at "all"`:   {held{}, held{"issues": "all"}},
	} {
		engine := hub(t, says.allows, map[string]held{"ada": says.has})
		engine.Agents["ada"] = &moduletest.Agent{Account: &module.Known{ID: "app-ada"}}
		all, err := engine.Accounts()
		if err != nil {
			t.Fatal(err)
		}
		if got := all["ada"].Failed; !strings.Contains(got, want) {
			t.Errorf("an account of %+v comes to %q, want %q", says, got, want)
		}
	}
}

// OF TWO LEVELS THE LOWER IS WHAT AN AGENT HAS, and none is the lowest.
func TestTheLowerOfTwoLevels(t *testing.T) {
	for _, c := range []struct{ a, b, want module.PermissionLevel }{
		{module.Read, module.Write, module.Read}, {module.Write, module.Read, module.Read}, {module.Write, module.Write, module.Write},
		{module.Write, "", ""}, {"", module.Read, ""}, {"", "", ""},
	} {
		if got := c.a.Lower(c.b); got != c.want {
			t.Errorf("the lower of %q and %q is %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
