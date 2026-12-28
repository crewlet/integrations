package moduletest

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// maxUndoing is the time that the engine takes for the undo of a plan, whatever was left of
// that for its writes.
const maxUndoing = 10 * time.Second

// whither is where a write of a plan goes: a text, or several with the names of ids between
// them.
type whither []piece

func (a *whither) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	if d.PeekKind() == '"' {
		var text piece
		err := text.UnmarshalJSONFrom(d)
		*a = whither{text}
		return err
	}
	var all []piece
	if err := jsonv2.UnmarshalDecode(d, &all); err != nil {
		return err
	}
	for _, p := range all {
		if p.file != "" || p.secret != "" {
			return errors.New("an address is a text, or a list of texts and of from")
		}
	}
	*a = all
	return nil
}

// with is the address with an id wherever it needs one.
func (a whither) with(id func(of string) string) string {
	var all strings.Builder
	for _, p := range a {
		if all.Write(p.text); p.from != "" {
			all.WriteString(id(p.from))
		}
	}
	return all.String()
}

// gap is how an id is read that nobody knows yet.
func gap(of string) string { return "{" + of + "}" }

// takes is an error where an id is the host of the address, or a part of it.
func (a whither) takes() error {
	for i, p := range a {
		_, behind, _ := strings.Cut(a[:i].with(gap), "://")
		if p.from != "" && !strings.Contains(behind, "/") {
			return fmt.Errorf("its address has %q before its path, where only the host is", p.from)
		}
	}
	return nil
}

// takesChain holds what the writes of a plan need of each other to what the earlier ones bring.
func (p *planned) takesChain() error {
	var all []error
	calls, brings := map[string]bool{}, map[string]bool{}
	needs := func(at string, w *planWrite) {
		for _, piece := range slices.Concat([]piece(w.URL), w.Body) {
			switch {
			case piece.from == "":
				continue
			case !brings[piece.from]:
				there := cmp.Or(strings.Join(slices.Sorted(maps.Keys(brings)), ", "), "none")
				all = append(all, fmt.Errorf("%s needs %q, and no write before it brings that: it is the name of a write and one under "+
					"its answer, as edit.id (there is %s)", at, piece.from, there))
			case p.Each:
				all = append(all, fmt.Errorf("%s needs %q, and each says that every write stands by itself", at, piece.from))
			}
		}
	}
	for i := range p.writes {
		w, at := &p.writes[i], fmt.Sprintf("writes[%d]", i)
		if needs(at, w); w.Name == "" {
			continue
		}
		all = append(all, asChosen(at+".name", w.Name))
		if calls[w.Name] {
			all = append(all, fmt.Errorf("%s.name is %q, as that of a write before it", at, w.Name))
		}
		calls[w.Name] = true
		for name := range w.Answer {
			brings[w.Name+"."+name] = true
		}
	}
	if p.Staged && (p.Each || len(p.writes) < 2) {
		all = append(all, errors.New("staged says that the writes take effect with the last of them: it goes with two or more, and without each"))
	}
	if p.Undo == nil {
		return errors.Join(all...)
	}
	if needs("undo", p.Undo); !p.Staged {
		all = append(all, errors.New("undo throws away what has no effect yet: it goes with staged"))
	}
	if p.Undo.Name != "" || len(p.Undo.Answer) > 0 || slices.ContainsFunc(p.Undo.Body, func(b piece) bool { return b.file != "" }) {
		all = append(all, errors.New("undo has no name, no answer and no file"))
	}
	return errors.Join(all...)
}

// learns puts into ids what the answer to w brings of what another write needs, and says why
// nothing more is sent where that is no id.
func (p *planned) learns(w *planWrite, told Told, ids map[string]string) (unsaid string) {
	if told.Outcome != Made || w.Name == "" {
		return ""
	}
	for _, name := range slices.Sorted(maps.Keys(w.Answer)) {
		of := w.Name + "." + name
		if !p.needs(of) {
			continue
		}
		if !recorded.MatchString(told.Answer[name]) {
			return fmt.Sprintf("the vendor made the one before it, and its answer doesn't say its id: at %s it has %q", w.Answer[name], told.Answer[name])
		}
		ids[of] = told.Answer[name]
	}
	return ""
}

// needs is whether a write of the plan, or its undo, needs this.
func (p *planned) needs(of string) bool {
	has := func(w planWrite) bool {
		return slices.ContainsFunc(slices.Concat([]piece(w.URL), w.Body), func(p piece) bool { return p.from == of })
	}
	return slices.ContainsFunc(p.writes, has) || p.Undo != nil && has(*p.Undo)
}

// undoes sends the undo of a staged plan that stopped before its last write took effect, and
// is all with what came of it. Where the last one may have been done, it sends nothing.
func (r *run) undoes(ctx context.Context, p *planned, all []Told, ids map[string]string) []Told {
	may := func(t Told) bool { return t.Outcome == Made || t.Outcome == Unknown }
	if !p.Staged || may(all[len(all)-1]) || !slices.ContainsFunc(all, may) {
		return all
	}
	if p.Undo == nil {
		r.t.Logf("what the plan began may still be there: it has no undo")
		return all
	}
	for _, piece := range slices.Concat([]piece(p.Undo.URL), p.Undo.Body) {
		if piece.from != "" && ids[piece.from] == "" {
			r.t.Logf("what the plan began may still be there: nobody knows %s, which its undo needs", gap(piece.from))
			return all
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxUndoing)
	defer cancel()
	told := Told{To: p.Undo.To, Outcome: NotSent}
	r.makes(ctx, *p.Undo, ids, &told)
	return append(all, told)
}
