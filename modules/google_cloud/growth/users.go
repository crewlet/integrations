package growth

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Users is what Crewlet does itself of what a person does otherwise, while somebody who looks
// after the product's users is signed in for the company.
//
// NO CALL OF AN AGENT IS MADE WITH THAT SIGN-IN. It adds agents' accounts, reads what they are and
// takes them out, and nothing else.
type Users struct {
	// Keep is the company's value that they signed in for. The product's definition has it
	// `optional: true`, and an auth of the same name that signs with it.
	Keep string

	// Who may sign in for that, as the product calls them.
	Who string

	// Gives makes the agent's account its level at these entries, and nothing above that. Takes
	// takes it out of these.
	Gives, Takes func(ctx context.Context, run *module.Run, q module.Question, m module.Member, entries []string) (Left, error)

	// Entries are what the product calls them: properties. Undo is what a person does so that
	// the account with this email is out of these.
	Entries string
	Undo    func(email string, entries []string) module.Waits
}

// Left are entries at which Google did not let whoever signed in do it, which a person then does,
// and Said is Google's word at the first of them. Barred says that Google let them do nothing
// there, and else it is what was asked for that it did not take.
type Left struct {
	Entries []string
	Said    string
	Barred  bool

	// Why is the product's own sentence where Google was not asked, or said nothing that helps.
	// It stands in the place of Said.
	Why string
}

// Each does something at every entry. ONE THAT GOOGLE REFUSES KEEPS NONE OF THE OTHERS BACK: who
// signed in may look after some of them alone.
func Each(entries []string, do func(entry string) error) (Left, error) {
	var out Left
	for _, entry := range entries {
		err := do(entry)
		if err == nil {
			continue
		}
		f, is := errors.AsType[*Fault](err)
		if !is || f.Down() {
			return out, err
		}
		if len(out.Entries) == 0 {
			out.Said = f.Said
		}
		out.Barred = out.Barred || f.Outcome == module.OutcomeForbidden || f.Outcome == module.OutcomeRefused
		out.Entries = append(out.Entries, entry)
	}
	return out, nil
}

// Unseen reports whether err is Google's no to whoever signed in, or that it shows them nothing
// there. What they can't read is not known, and nothing else has failed.
func Unseen(err error) bool {
	return Came(err, module.OutcomeForbidden) || Came(err, module.OutcomeGone) || Came(err, module.OutcomeRefused)
}

// users is that of a company where somebody is signed in, and nil for any other.
func (i Identity) users(q module.Question) *Users {
	if i.Users == nil || !q.Company.Has(i.Users.Keep) {
		return nil
	}
	return i.Users
}

// dropped are the entries that the agent had last, has no longer in its scope, and where its account
// is still something at Google.
func dropped(m module.Member, has map[string]string) []string {
	if m.Applied == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(m.Applied.Scope), func(entry string) bool {
		return slices.Contains(m.Scope, entry) || has[entry] == ""
	})
}

// takenOut takes the account of an agent that was turned off out of the product, and adds that to
// what the step did.
//
// THE AGENT IS OFF WHATEVER COMES OF IT: its account is, or the engine asks for no token of it here.
// So what Google does not let go of is said, and fails nothing.
func (u *Users) takenOut(ctx context.Context, run *module.Run, q module.Question, m module.Member, out module.ChangeAnswer) module.ChangeAnswer {
	entries := slices.Clone(m.Scope)
	if m.Applied != nil {
		entries = append(entries, m.Applied.Scope...)
	}
	slices.Sort(entries)
	entries = slices.Compact(entries)
	if len(entries) == 0 {
		return out
	}
	if out.Did == "" {
		out.Did = "Turned its Google account off"
	}
	left, err := u.Takes(ctx, run, q, m, entries)
	switch {
	case err != nil:
		out.Did += ". Crewlet could not take it out of its " + u.Entries + ". " + u.Undo(Email(q, m.Agent), entries).For
	case len(left.Entries) > 0:
		out.Did += ". " + u.Undo(Email(q, m.Agent), left.Entries).For + left.because()
	default:
		out.Did += ", and took it out of its " + u.Entries
	}
	return out
}

// because is why a person does something that Crewlet does otherwise.
func (l Left) because() string {
	said := strings.TrimRight(l.Said, ". ")
	switch {
	case l.Why != "":
		return ". " + l.Why
	case said == "":
		return ""
	}
	return ". Google did not let Crewlet do it: " + Line(said, 200)
}
