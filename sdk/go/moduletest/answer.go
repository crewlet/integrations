package moduletest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"
)

// What a card and a line under a form have room for, in characters.
const (
	maxFacts   = 8
	maxFound   = 20
	maxTitle   = 80
	maxFact    = 200
	maxSaid    = 600
	maxAddress = 1000

	// maxName is how long an id is that the engine keeps, in bytes.
	maxName = 256
)

// What an answer about the company can find, and one about the webhook.
var (
	companyKinds = []module.Kind{
		module.ApprovalRequired, module.GrantShort, module.GrantExcess,
		module.LevelUnavailable, module.RegistrationOrphaned, module.CoveragePartial,
	}
	webhookKinds = []module.Kind{
		module.IngressBlocked, module.IngressPending, module.DeliveriesMissed,
		module.ApprovalRequired, module.RegistrationOrphaned, module.CoveragePartial,
	}
)

// takes holds an answer about the company to what the engine takes, and leaves of its
// words what a person reads.
func (e *Engine) takes(a *module.CompanyAnswer) error {
	if len(a.Facts) > maxFacts {
		return fmt.Errorf("the engine takes %d facts, and these are %d", maxFacts, len(a.Facts))
	}
	for i := range a.Facts {
		f := &a.Facts[i]
		f.Label, f.Value = e.shown(f.Label, maxTitle), e.shown(f.Value, maxFact)
	}
	return errors.Join(e.def.Company.takesKept(a.Keep), e.takesFound(a.Found, companyKinds))
}

// takesKept holds the ids and names of an answer to what the program brings of the company,
// or of an agent.
func (p *party) takesKept(keep map[string]string) error {
	for name, value := range keep {
		switch k := p.Keeps[name]; {
		case k.By != byProgram:
			return fmt.Errorf("the engine keeps no %q for the program: write by: program where the definition keeps it", name)
		case k.Secret:
			return fmt.Errorf("%q is a secret, which the engine kept as the request brought it: leave it out of keep", name)
		case value == "" || len(value) > maxAddress || inLine(value) != value:
			return fmt.Errorf("%q is no id or name to keep: %.120q", name, value)
		}
	}
	return nil
}

// takesFound holds what an answer finds to it.
func (e *Engine) takesFound(found []module.Found, kinds []module.Kind) error {
	if len(found) > maxFound {
		return fmt.Errorf("the engine takes %d things found, and these are %d", maxFound, len(found))
	}
	for i := range found {
		f := &found[i]
		if !slices.Contains(kinds, f.Kind) {
			return fmt.Errorf("%q is no kind of thing that this answer finds: it finds %q", f.Kind, kinds)
		}
		if _, is := e.def.Company.Settings[f.About]; f.About != "" && !is {
			return fmt.Errorf("it finds something about %q, which is no setting of the company's", f.About)
		}
		f.Title, f.Said, f.Remedy, f.URL = e.shown(f.Title, maxTitle), e.shown(f.Said, maxSaid), e.shown(f.Remedy, maxSaid), e.link(f.URL)
		if f.Title == "" || f.Said == "" {
			return fmt.Errorf("the %s that it finds (found[%d]) needs a title and said, a sentence about it", f.Kind, i)
		}
	}
	return nil
}

// untaken is why the engine does not take an answer.
func untaken(format string, args ...any) error {
	return fmt.Errorf("the engine does not take the answer: "+format, args...)
}

// refused is a program's refusal as an error, with what a person reads of its words.
func (e *Engine) refused(r *module.Refused) error {
	r.Said, r.Remedy, r.URL = e.shown(r.Said, maxSaid), e.shown(r.Remedy, maxSaid), e.link(r.URL)
	if r.Said == "" {
		return errors.New("the engine does not take the answer: it refuses without a word about why")
	}
	return r
}

func isRefusal(err error) bool {
	_, is := errors.AsType[*module.Refused](err)
	return is
}

// inLine is words as a person reads them, all in one line. What nobody sees is a space.
func inLine(words string) string {
	return strings.Join(strings.FieldsFunc(words, func(r rune) bool { return unicode.IsSpace(r) || unicode.In(r, unicode.Cc, unicode.Cf) }), " ")
}

// isName is whether the engine keeps this as an id or a name of the vendor's.
func isName(s string) bool { return s != "" && len(s) <= maxName && inLine(s) == s }

func areNames(all []string) bool {
	return !slices.ContainsFunc(all, func(s string) bool { return !isName(s) })
}

// shown is what a person reads of words that have room for this many characters.
func (e *Engine) shown(words string, most int) string {
	words = inLine(words)
	if all := []rune(words); len(all) > most {
		e.t.Logf("a person reads %d of these %d characters: %s", most, len(all), words)
		return strings.TrimSpace(string(all[:most-1])) + "…"
	}
	return words
}

// link is an address a person can open, and empty for any other.
func (e *Engine) link(address string) string {
	if address == "" || strings.HasPrefix(address, "https://") && len(address) <= maxAddress && inLine(address) == address && !strings.Contains(address, " ") {
		return address
	}
	e.t.Logf("a person sees no link for %q: it is no https address", address)
	return ""
}
