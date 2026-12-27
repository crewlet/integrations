package moduletest

import (
	"errors"
	"fmt"
	"slices"
	"strings"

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
)

var kinds = []module.Kind{
	module.ApprovalRequired, module.GrantShort, module.GrantExcess,
	module.LevelUnavailable, module.RegistrationOrphaned, module.CoveragePartial,
}

// takes holds an answer about the company to what the engine takes, and leaves of its
// words what a person reads.
func (e *Engine) takes(a *module.CompanyAnswer) error {
	for name, value := range a.Keep {
		switch k := e.def.Company.Keeps[name]; {
		case k.By != byProgram:
			return fmt.Errorf("the engine keeps no %q for the program: write by: program where the definition keeps it", name)
		case k.Secret:
			return fmt.Errorf("%q is a secret, which the request that brings it has kept", name)
		case value == "" || len(value) > maxAddress || inLine(value) != value:
			return fmt.Errorf("%q is no id or name to keep: %.120q", name, value)
		}
	}
	if len(a.Facts) > maxFacts || len(a.Found) > maxFound {
		return fmt.Errorf("the engine takes %d facts and %d things found, and these are %d and %d", maxFacts, maxFound, len(a.Facts), len(a.Found))
	}
	for i := range a.Facts {
		f := &a.Facts[i]
		f.Label, f.Value = e.shown(f.Label, maxTitle), e.shown(f.Value, maxFact)
	}
	for i := range a.Found {
		f := &a.Found[i]
		if !slices.Contains(kinds, f.Kind) {
			return fmt.Errorf("%q is no kind of thing a program finds", f.Kind)
		}
		if _, is := e.def.Company.Settings[f.About]; f.About != "" && !is {
			return fmt.Errorf("it finds something about %q, which is no setting of the company's", f.About)
		}
		f.Title, f.Said, f.Remedy, f.URL = e.shown(f.Title, maxTitle), e.shown(f.Said, maxSaid), e.shown(f.Remedy, maxSaid), e.link(f.URL)
		if f.Title == "" || f.Said == "" {
			return errors.New("it finds something without a title, or without a sentence about it")
		}
	}
	return nil
}

// refused is a program's refusal as an error, with what a person reads of its words.
func (e *Engine) refused(r *module.Refused) error {
	r.Said, r.Remedy, r.URL = e.shown(r.Said, maxSaid), e.shown(r.Remedy, maxSaid), e.link(r.URL)
	if r.Said == "" {
		return errors.New("the engine does not take the answer: it refuses without a word about why")
	}
	return r
}

// inLine is words as a person reads them, all in one.
func inLine(words string) string { return strings.Join(strings.Fields(words), " ") }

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
