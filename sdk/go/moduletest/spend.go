package moduletest

import (
	"cmp"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Limits are what the company lets its agents spend in one ad account. Both amounts are in
// millionths of the currency, as those of [module.Money] are. One that is 0 is not set, and
// then no agent spends there.
type Limits struct {
	Currency string

	// PerChange is the most that one call may add to what the account can spend in a day, and
	// Daily the most that this may come to.
	PerChange, Daily int64
}

// unit is how many millionths make one of a currency, and maxAmount the most of them that a
// limit can name.
const (
	unit      = 1_000_000
	maxAmount = 1_000_000_000_000 * unit
)

// currency is how one is written.
var currency = regexp.MustCompile(`^[A-Z]{3}$`)

// spends is what a definition says of the ad accounts that the company limits.
type spends struct {
	Account struct{ Shape *shape }
}

// money is [module.Money] as the protocol has it, with each amount as a text.
type money struct {
	Currency string `json:"currency"`
	Adds     string `json:"adds"`
	Daily    string `json:"daily"`
	Serves   bool   `json:"serves"`
	State    string `json:"state"`
}

// takesMoney holds what a plan says of money to what a limit can be compared with.
func (r *run) takesMoney(p *planned) error {
	m, spending := p.Money, r.def.Spend
	switch {
	case p.Class != module.ClassSpend && m != nil:
		return fmt.Errorf("money is there, and the class is %s: only a plan that is of the class spend has it", p.Class)
	case p.Class != module.ClassSpend:
		return nil
	case spending == nil:
		return errors.New("class is spend, and the definition has no spend, which says of what accounts the company limits that")
	case m == nil:
		return errors.New("money is not there, and the class is spend: the engine has to know what the call adds to a day")
	}
	var all []error
	if p.Account.ID == "" {
		all = append(all, errors.New("account.id is empty, and says which account the company has limited"))
	} else {
		all = append(all, spending.Account.Shape.takes("account.id", p.Account.ID))
	}
	if !currency.MatchString(m.Currency) {
		all = append(all, fmt.Errorf("money.currency is %q, and one is three capital letters", m.Currency))
	}
	adds, noAdds := amount("money.adds", m.Adds)
	daily, noDaily := amount("money.daily", m.Daily)
	if all = append(all, noAdds, noDaily); noAdds == nil && noDaily == nil && min(daily, daily+adds) < 0 {
		all = append(all, fmt.Errorf("money.daily is %d and money.adds %d, and no account spends less than nothing in a day", daily, adds))
	}
	p.PlanAnswer.Money = &module.Money{Currency: m.Currency, Adds: adds, Daily: daily, Serves: m.Serves, State: r.shown(m.State, maxFact)}
	return errors.Join(all...)
}

// amount reads one that stands here.
func amount(at, text string) (int64, error) {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != text || n < -maxAmount || n > maxAmount {
		return 0, fmt.Errorf("%s is %q, and an amount is a whole number of millionths as a text, up to a trillion of the currency", at, text)
	}
	return n, nil
}

// within is an error where the company does not let an agent spend what the plan does.
func (e *Engine) within(p *planned) error {
	m := p.PlanAnswer.Money
	if m == nil {
		return nil
	}
	in, limits := p.Account.ID, e.Spend[p.Account.ID]
	sum := func(millionths int64) string {
		text := big.NewRat(millionths, unit).FloatString(6)
		return strings.TrimSuffix(strings.TrimRight(text, "0"), ".") + " " + m.Currency
	}
	switch day := m.Daily + m.Adds; {
	case limits.PerChange <= 0 || limits.Daily <= 0:
		return fmt.Errorf("the company has not said what agents may spend in %s: it takes both limits (Engine.Spend)", in)
	case limits.Currency != m.Currency:
		return fmt.Errorf("the limits for %s are in %s, and the account has %s", in, cmp.Or(limits.Currency, "no currency"), m.Currency)
	case m.Adds > limits.PerChange:
		return fmt.Errorf("one call may add %s to a day of %s, and this one adds %s", sum(limits.PerChange), in, sum(m.Adds))
	case m.Adds > 0 && day > limits.Daily:
		return fmt.Errorf("a day of %s may come to %s, and this call makes it %s", in, sum(limits.Daily), sum(day))
	case !m.Serves:
		return fmt.Errorf("the vendor shows no ads of %s now: %s", in, cmp.Or(m.State, "it is not said why"))
	}
	return nil
}

// spendsNow is an error where a plan that is made again, once its call is allowed, says of
// money what the engine does not take, or goes past what the company lets it spend by then.
func (e *Engine) spendsNow(again *planned, signs []string) error {
	if err := e.making(signs, nil).takesMoney(again); err != nil {
		return fmt.Errorf("the engine does not take the plan when it asks again: %w", err)
	}
	if err := e.within(again); err != nil {
		return fmt.Errorf("the engine does not make the call that was allowed: %w", err)
	}
	return nil
}

// takesAccounts holds the ad accounts that a program lists to such as a plan can name.
func (e *Engine) takesAccounts(all []module.SpendAccount) error {
	if len(all) > 0 && e.def.Spend == nil {
		return errors.New("it lists accounts under spend, and the definition has no spend")
	}
	before := map[string]bool{}
	for i := range all {
		a := &all[i]
		if err := offers(before, "account", a.ID); err != nil {
			return err
		}
		if !recorded.MatchString(a.ID) {
			return fmt.Errorf("it offers the account %q, which is %s", a.ID, notRecorded)
		}
		if err := e.def.Spend.Account.Shape.takes("the account", a.ID); err != nil {
			return err
		}
		if a.Currency != "" && !currency.MatchString(a.Currency) {
			return fmt.Errorf("it offers the account %q with the currency %q, and one is three capital letters", a.ID, a.Currency)
		}
		a.Name = e.shown(a.Name, maxFact)
	}
	return nil
}
