package moduletest

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"
)

// maxDrawn is the most bytes of a text that somebody runs.
const maxDrawn = 64 << 10

// runs is what of a setting says that a person answers it with what a text prints, which
// the program writes.
type runs struct {
	By, Label, Language string
	From                []string // the settings and the one key, as company.<name>
}

// languages are what a text can be written in, as the form colours it. The last is for one in
// none, such as a public key.
var languages = []string{"sh", "json", "yaml", "sql", "text"}

// settled is why the engine would not take it.
func (r *runs) settled() error {
	for _, of := range []struct {
		key string
		has bool
	}{{"by", r.By != ""}, {"label", r.Label != ""}, {"language", r.Language != ""}, {"from", len(r.From) > 0}} {
		if !of.has {
			return fmt.Errorf("needs %s", of.key)
		}
	}
	if !slices.Contains(languages, r.Language) {
		return fmt.Errorf("has the language %q, and it is one of %s", r.Language, strings.Join(languages, ", "))
	}
	return nil
}

// holdsKey is how a private key looks in a text.
var holdsKey = regexp.MustCompile("-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")

// Draw has the program write the text that a person runs to answer a setting of the
// company's, by what stands in [Engine.Given]. As in the form, not every other answer has to
// be there yet, and the engine has made the key.
func (e *Engine) Draw(setting string) (module.DrawAnswer, error) {
	e.t.Helper()
	from := e.def.Company.Settings[setting].Run
	if from == nil {
		return module.DrawAnswer{}, fmt.Errorf("the definition has no run in company.settings.%s", setting)
	}
	r := &run{Engine: e, do: "draw", within: 10 * time.Second, memory: &memory{}, from: from.From}
	var answer struct {
		module.DrawAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(map[string]any{"setting": setting}, &answer); err != nil {
		return module.DrawAnswer{}, err
	}
	text := answer.Text
	switch {
	case (text == "") == (answer.Refused == nil):
		return module.DrawAnswer{}, untaken("it has one of a text and refused")
	case answer.Refused != nil:
		return module.DrawAnswer{}, e.refused(answer.Refused)
	case len(text) > maxDrawn:
		return module.DrawAnswer{}, untaken("its text has %d bytes, and %d KiB is the most", len(text), maxDrawn>>10)
	case strings.ContainsFunc(text, func(r rune) bool {
		return r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r))
	}):
		return module.DrawAnswer{}, untaken("its text has a character that nobody can see")
	case holdsKey.MatchString(text):
		return module.DrawAnswer{}, untaken("its text holds a private key")
	}
	return answer.DrawAnswer, nil
}

// only leaves of what a question tells of the company what a text is written from.
func only(told module.Values, from []string) {
	maps.DeleteFunc(told, func(name string, _ any) bool {
		name, _, _ = strings.Cut(name, ".")
		return !slices.Contains(from, "company."+name)
	})
}
