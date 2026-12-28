package moduletest_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	office     = "testdata/office"
	officeAt   = "https://eu.office.example.com/v1/"
	officesKey = "the-key-of-the-office"
)

// building is a vendor whose accounts are good for all that it has, each as far as the
// account has a right there.
type building struct {
	mu   sync.Mutex
	made int
	all  []*tenant
}

type tenant struct {
	ID     string            `json:"id"`
	For    string            `json:"for"` // the mark that the program puts on what it makes
	On     bool              `json:"on"`
	Rights map[string]string `json:"rights"` // its level, by what it is a right to
}

func (b *building) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.URL.Host != "eu.office.example.com" || r.Header.Get("Authorization") != "Bearer "+officesKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/accounts"), "/")[1:]
	if len(parts) == 0 {
		if r.Method == http.MethodPost {
			b.made++
			b.all = append(b.all, &tenant{ID: fmt.Sprintf("a-%d", b.made), Rights: map[string]string{}})
			_ = json.NewDecoder(r.Body).Decode(b.all[len(b.all)-1])
		}
		found := []*tenant{}
		for _, a := range b.all {
			if a.For == r.URL.Query().Get("for") {
				found = append(found, a)
			}
		}
		_ = json.NewEncoder(w).Encode(found)
		return
	}
	at := slices.IndexFunc(b.all, func(a *tenant) bool { return a.ID == parts[0] })
	if at < 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	a := b.all[at]
	switch parts[1] {
	case "on", "off":
		a.On = parts[1] == "on"
	case "rights":
		if delete(a.Rights, parts[2]); r.Method == http.MethodPut {
			a.Rights[parts[2]] = r.URL.Query().Get("level")
		}
	case "tokens":
		b.made++
		fmt.Fprintf(w, `{"id":"t-%d","token":"the-token-%d-of-%s"}`, b.made, b.made, a.ID)
		return
	case "gone":
		b.all = slices.Delete(b.all, at, at+1)
	}
	fmt.Fprint(w, "{}")
}

// stands is what the vendor has by now.
func (b *building) stands() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var all []string
	for _, a := range b.all {
		all = append(all, fmt.Sprintf("%s for %s, on %t, %v", a.ID, a.For, a.On, a.Rights))
	}
	return cmp.Or(strings.Join(all, "; "), "nothing")
}

// shares is a program that sees to an agent's right to one of the things that the vendor
// has, with an account that the agent has for all of them. told is where else it heard that
// the agent is, for each change.
func shares(right string, told *[]module.Beside) module.Program {
	find := func(ctx context.Context, run *module.Run, m module.Member) (a tenant, err error) {
		if m.Account == nil && m.Tried.IsZero() && len(m.Beside) == 0 {
			return a, nil // nobody has made one, whatever stands there under this name
		}
		var all []tenant
		if err = asksOf(ctx, run, "company", http.MethodGet, officeAt+"accounts?for="+m.Handle, nil, &all); len(all) > 0 {
			a = all[0]
		}
		return a, err
	}
	return module.Program{
		Accounts: func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
			return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
				a, err := find(ctx, run, m)
				level := a.Rights[right]
				if err != nil || a.ID == "" || m.Account == nil && level == "" { // else it is another product's by now
					return module.Account{}, err
				}
				return module.Account{There: true, On: a.On && level != "", ID: a.ID, Access: module.Access{Level: level}}, nil
			}), nil
		},
		Options: func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
			return module.OptionsAnswer{}, nil
		},
		Change: func(ctx context.Context, run *module.Run, q module.ChangeQuestion) (did module.ChangeAnswer, err error) {
			m, id := q.Agent, q.AccountID()
			*told = m.Beside
			asks := func(method, path string) {
				var into struct{ ID string }
				if err == nil {
					err = asksOf(ctx, run, "company", method, officeAt+"accounts/"+id+path, nil, &into)
				}
				did.Made = into.ID
			}
			switch q.Change {
			case "create":
				a, no := find(ctx, run, m)
				if err = no; err == nil && a.ID == "" {
					all := []tenant{{}}
					err = asksOf(ctx, run, "company", http.MethodPost, officeAt+"accounts?for="+m.Handle, map[string]string{"for": m.Handle}, &all)
					a = all[0]
				}
				did.ID, id = a.ID, a.ID
				asks(http.MethodPut, "/on")
				asks(http.MethodPut, "/rights/"+right+"?level="+m.Level)
				var kept *module.Kept
				ctx, kept = module.Keep(ctx, "agent.token", "token")
				asks(http.MethodPost, "/tokens")
				err = cmp.Or(err, kept.Err())
			case "disable":
				asks(http.MethodDelete, "/rights/"+right)
				if !slices.ContainsFunc(m.Beside, func(b module.Beside) bool { return b.On }) {
					asks(http.MethodPut, "/off")
				}
				did.Off = true
			case "remove":
				if len(m.Beside) == 0 {
					asks(http.MethodDelete, "/gone")
				}
				did.Gone = true
			}
			return did, err
		},
	}
}

// offices is the engine for the office, with what the company gave there.
func offices(t *testing.T, p module.Program, vendor http.Handler) (engine, mail, forms *moduletest.Engine) {
	t.Helper()
	engine = moduletest.New(t, office+"/module.yaml", p, vendor)
	maps.Copy(engine.Given, module.Values{"tenant": "acme", "region": "europe", "key": officesKey})
	mail, forms = engine.Product("office_mail"), engine.Product("office_forms")
	mail.Given["domain"] = "acme.example"
	return engine, mail, forms
}

// wholeOffice is a program for all of the office, whose agents have one account for all of it.
func wholeOffice(told *[]module.Beside) module.Program {
	p, mail, forms := shares("calendar", told), shares("mail", told), shares("forms", told)
	p.Company = func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
		return module.CompanyAnswer{}, nil
	}
	mail.Tools = map[string]module.Tool{"find_mail": func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return nil, nil }}
	forms.Atlas = map[string]module.AtlasPart{"forms": nothing}
	p.Products = map[string]module.Program{"office_mail": mail, "office_forms": forms}
	return p
}

// PRODUCTS MAY SHARE ONE ACCOUNT OF AN AGENT'S. The first makes it, the others find it, and
// each is told where else the agent is: so nobody turns it off while another product works
// with it, or deletes it while another one has it.
func TestAnAccountThatProductsShare(t *testing.T) {
	var told []module.Beside
	vendor := &building{}
	engine, mail, forms := offices(t, wholeOffice(&told), vendor)
	const itself, asMail, asForms = "office", "office_mail", "office_forms"
	for _, step := range []struct {
		at     *moduletest.Engine
		off    bool // whether the company has turned the agent off there by now
		change string
		beside []module.Beside
		stands string
	}{
		{mail, false, "create", nil, "a-1 for ada, on true, map[mail:read]"},
		{forms, false, "create", []module.Beside{{Name: asMail, On: true}}, "a-1 for ada, on true, map[forms:read mail:read]"},
		{engine, false, "create", []module.Beside{{Name: asForms, On: true}, {Name: asMail, On: true}}, "a-1 for ada, on true, map[calendar:read forms:read mail:read]"},
		{mail, true, "disable", []module.Beside{{Name: itself, On: true}, {Name: asForms, On: true}}, "a-1 for ada, on true, map[calendar:read forms:read]"},
		{engine, true, "disable", []module.Beside{{Name: asForms, On: true}, {Name: asMail}}, "a-1 for ada, on true, map[forms:read]"},
		{forms, true, "disable", []module.Beside{{Name: itself}, {Name: asMail}}, "a-1 for ada, on false, map[]"},
		{engine, true, "remove", []module.Beside{{Name: asForms}, {Name: asMail}}, "a-1 for ada, on false, map[]"},
		{forms, true, "remove", []module.Beside{{Name: asMail}}, "a-1 for ada, on false, map[]"},
		{mail, true, "remove", nil, "nothing"},
	} {
		if step.at.Agents["ada"] == nil {
			step.at.Agents["ada"] = &moduletest.Agent{}
		}
		step.at.Agents["ada"].Off = step.off
		if _, err := step.at.Change("ada", step.change); err != nil {
			t.Fatalf("%s, with %v beside: %v", step.change, step.beside, err)
		}
		if !slices.Equal(told, step.beside) {
			t.Errorf("%s: beside is %v, want %v", step.change, told, step.beside)
		}
		if got := vendor.stands(); got != step.stands {
			t.Errorf("after the %s the vendor has %s, want %s", step.change, got, step.stands)
		}
	}
}

// A question about a product has what the company gave for the module itself beside what
// it gave there, and requests are signed with both. No secret of either is told.
func TestAProductsQuestion(t *testing.T) {
	var told []module.Beside
	p := wholeOffice(&told)
	dump := func(q module.Question) string {
		return fmt.Sprintf("%s %s %q %s %v %v %t\n", q.Module.Name, q.Module.Version, q.Product, q.Connection, q.Company, q.Base, q.Base == nil)
	}
	p.Company = func(_ context.Context, _ *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
		return module.CompanyAnswer{Facts: []module.Fact{{Label: "Asked", Value: dump(q.Question)}}}, nil
	}
	p.Products["office_mail"].Tools["find_mail"] = func(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
		read := dump(q.Question)
		for _, as := range []string{"company", "agent"} {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, officeAt+"mails", nil)
			if err != nil {
				return nil, err
			}
			read += says(run.HTTP(as).Do(req)) + "\n"
		}
		return read, nil
	}
	engine, mail, _ := offices(t, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed := r.Header.Get("Authorization")
		fmt.Fprintf(w, "%q %s %t, and the office has %s", r.Header.Get("X-Domain"), signed, signed == "Bearer "+officesKey, officesKey)
	}))
	engine.Given["owner"] = "o-1"
	if got := mail.Addresses.Back + " " + mail.Addresses.Webhook; got != "https://crewlet.example.com/trips/office_mail https://crewlet.example.com/webhooks/office_mail" {
		t.Errorf("the product's addresses are %s", got)
	}

	got, err := engine.Company(true)
	const company = "map[key:true owner:o-1 region:europe region.host:eu tenant:acme]"
	if want := `office 0.1.0 "" office ` + company + " map[] true"; err != nil || got.Facts[0].Value != want {
		t.Errorf("the module's own question is %+v, %v; want %s", got.Facts, err, want)
	}
	mail.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	read, err := mail.Tool("ada", "find_mail", map[string]any{"words": "invoice"})
	if want := `office 0.1.0 "office_mail" office_mail map[domain:acme.example] ` + company + " false\n" +
		`"acme.example" Bearer [withheld] true, and the office has [withheld]` + "\n" +
		`"" Bearer [withheld] false, and the office has [withheld]` + "\n"; err != nil || read != want {
		t.Errorf("the product's is\n%s, %v; want\n%s", read, err, want)
	}

	delete(engine.Given, "key")
	const yet = "the engine asks nothing yet, as the connection to office is not set up: key has no answer"
	if _, err = mail.Tool("ada", "find_mail", map[string]any{"words": "invoice"}); err == nil || err.Error() != yet {
		t.Errorf("without the office's key: %v, want %s", err, yet)
	}
}

// What the engine keeps for a product stands at its own connection.
func TestAProductKeepsNothingAtItsBase(t *testing.T) {
	var told []module.Beside
	p := wholeOffice(&told)
	mail := p.Products["office_mail"]
	mail.Change = func(ctx context.Context, run *module.Run, _ module.ChangeQuestion) (module.ChangeAnswer, error) {
		ctx, kept := module.Keep(ctx, "base.owner", "id")
		err := asksOf(ctx, run, "company", http.MethodPost, officeAt+"accounts?for=ada", nil, &[]tenant{})
		return module.ChangeAnswer{}, cmp.Or(err, kept.Err())
	}
	p.Products["office_mail"] = mail
	vendor := &building{}
	engine, at, _ := offices(t, p, vendor)
	at.Agents["ada"] = &moduletest.Agent{}
	_, err := at.Change("ada", "create")
	const want = `"base.owner" is kept at the connection to office, and a question about a product keeps nothing there`
	if err == nil || !strings.Contains(err.Error(), want) || engine.Given.Has("owner") || vendor.stands() != "nothing" {
		t.Errorf("a value of the base's is kept: %v, %v, and the vendor has %s", err, engine.Given, vendor.stands())
	}
}

// What a program has learnt with one key of the company's is no knowledge with another,
// and a product works with the key of its base.
func TestAProductsMemoryIsOfItsBaseToo(t *testing.T) {
	var told []module.Beside
	p := wholeOffice(&told)
	p.Products["office_mail"].Tools["find_mail"] = func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		n := 0
		_, err := run.Recall(ctx, "n", &n)
		return n, errors.Join(err, run.Remember(ctx, "n", n+1))
	}
	engine, mail, _ := offices(t, p, nil)
	mail.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	var got []string
	for _, tenant := range []string{"acme", "acme", "apex", "apex"} {
		engine.Given["tenant"] = tenant
		n, err := mail.Tool("ada", "find_mail", map[string]any{"words": "invoice"})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, n)
	}
	if want := []string{"0", "1", "0", "1"}; !slices.Equal(got, want) {
		t.Errorf("it remembers %v, want %v", got, want)
	}
}

// The account that a product's connection is to may be named by an answer at its base.
func TestAProductsOwnAccount(t *testing.T) {
	var told []module.Beside
	p := wholeOffice(&told)
	p.Products["office_forms"].Atlas["forms"] = tells(module.Entry{Kind: "service", Key: "signup",
		Relates: []module.Relation{{As: "runs_on", To: module.Target{Kind: "vendor_account"}}}})
	_, _, forms := offices(t, p, nil)
	got, err := forms.Atlas("forms")
	if err != nil {
		t.Fatal(err)
	}
	if key := got.Entries[0].Relates[0].To.Key; key != "office/acme" {
		t.Errorf("the account is %q, want office/acme", key)
	}
}

// A MODULE'S PRODUCTS AND THEIR PROGRAMS HAVE TO AGREE as the module and its own have to.
func TestAProductAndItsProgram(t *testing.T) {
	var told []module.Beside
	without, more := wholeOffice(&told), wholeOffice(&told)
	delete(without.Products, "office_forms")
	more.Products["office_fax"] = module.Program{}
	const mail, forms = "/products/office_mail.yaml", "/products/office_forms.yaml"
	for name, c := range map[string]struct {
		program        module.Program
		file, old, now string // what is another way in the module's files
		want           string // where AT is the module's folder
	}{
		"they agree": {program: wholeOffice(&told)},
		"no program for a product": {program: without, want: `AT/module.yaml: products/office_forms.yaml and the program's Products["office_forms"]: ` +
			"agent.access or agent.check is by: program, and the program has no Accounts\n" +
			"what agent.access or spend has to choose from is by: program, and the program has no Options\n" +
			"agent.access is by: program, and the program has no Change\n" + `atlas.parts.forms is by: program, and the program has no Atlas["forms"]`},
		"a product that is none": {program: more, want: `AT/module.yaml: the program has Products["office_fax"], and office has no such product`},
		"no file": {wholeOffice(&told), "/module.yaml", "office_forms]", "office_fax]",
			`AT/module.yaml names a product "office_fax": open AT/products/office_fax.yaml: no such file or directory`},
		"a name of its own": {wholeOffice(&told), mail, "title: Acme Mail", "name: mail\ntitle: Acme Mail",
			"AT" + mail + ": it has a name, a version or a program.protocol, which are the module's to say"},
		"a version of its own": {wholeOffice(&told), mail, "title: Acme Mail", "version: 0.2.0\ntitle: Acme Mail",
			"AT" + mail + ": it has a name, a version or a program.protocol, which are the module's to say"},
		"a program of its own": {wholeOffice(&told), forms, "program:\n", "program:\n  protocol: 1\n",
			"AT" + forms + ": it has a name, a version or a program.protocol, which are the module's to say"},
		"products of its own": {wholeOffice(&told), mail, "category: support", "category: support\nproducts: [office_fax]",
			"AT" + mail + ": it has products, and only the module has any"},
		"a tool from no level": {wholeOffice(&told), mail, "    writes: false", "    writes: false\n    from: admin",
			"AT" + mail + `: tools.find_mail is from "admin", and agent.access.levels has no such level`},
	} {
		t.Run(name, func(t *testing.T) {
			at := t.TempDir()
			if err := os.CopyFS(at, os.DirFS(office)); err != nil {
				t.Fatal(err)
			}
			if c.file != "" {
				text, err := os.ReadFile(filepath.Join(at, c.file))
				if err != nil || strings.Count(string(text), c.old) != 1 {
					t.Fatalf("%s has %q %d times, %v", c.file, c.old, strings.Count(string(text), c.old), err)
				}
				if err = os.WriteFile(filepath.Join(at, c.file), []byte(strings.Replace(string(text), c.old, c.now, 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if said := ends(t, func(t testing.TB) { moduletest.New(t, at+"/module.yaml", c.program, nil) }); said != strings.ReplaceAll(c.want, "AT", at) {
				t.Errorf("it says\n%s\nwant\n%s", said, c.want)
			}
		})
	}
	said := ends(t, func(t testing.TB) {
		moduletest.New(t, office+"/module.yaml", wholeOffice(&told), nil).Product("office_fax")
	})
	if want := `the definition of office has no product "office_fax"`; said != want {
		t.Errorf("an engine for a product that is none: %s, want %s", said, want)
	}
}

// ends is what a kit says as it ends a test, and empty where it does not.
func ends(t *testing.T, what func(testing.TB)) string {
	failed := make(chan string, 1)
	go func() {
		defer close(failed)
		what(&fatal{TB: t, said: failed})
	}()
	return <-failed
}
