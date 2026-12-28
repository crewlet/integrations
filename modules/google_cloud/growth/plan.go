package growth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Act is a call that changes something, in the words that an administrator reads.
type Act struct {
	Call *Call

	// To is what it does, as [module.PlanAnswer] has it, and About what it is done to.
	To, About string

	// Account is what it is made in, and Target the one thing there that it changes.
	Account module.PlanAccount
	Target  string

	Notes []string

	// Class is what the call comes to where the product judges that itself. Read, which no plan
	// is, leaves it to [Call.Class].
	Class Class

	// Final says that nobody can undo this call, though they can others of its method.
	Final bool

	// Money is what a call of [Spend] adds to a day.
	Money *module.Money

	// Changes are what an administrator reads where a call changes several things, ten at the
	// most. Without them that is one: About, and the fields of [Call.Changes].
	Changes []module.PlanChange

	// Judged is whatever the call rests on beside what it changes, and Answer what the agent
	// reads of Google's answer, by a name for each.
	Judged any
	Answer map[string]string
}

const (
	mostFields = 40
	mostTo     = 160
)

var targetShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`) })

var classes = map[Class]module.Class{
	Operate: module.ClassOperate, Public: module.ClassPublic, Spend: module.ClassSpend, Admin: module.ClassAdmin,
}

// Plan is the plan of an act that one of these tools was called for.
func (c *Catalog) Plan(ctx context.Context, tool string, a Act) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	class, changes := a.Class, a.Call.Changes()
	if class == Read {
		class = a.Call.Class()
	}
	switch {
	case class == Read || class == Never:
		return none, fmt.Errorf("%s is no change that can be planned", a.Call.Op.ID)
	case class == Admin && tool == "change":
		return none, Refuse("What this changes takes an administrator's word at the level %s. Call it with the tool administer.", c.Needs[Admin])
	case class == Spend && a.Money == nil:
		return none, fmt.Errorf("%s spends, and its plan does not say what", a.Call.Op.ID)
	case a.Changes != nil:
	case a.Call.Given != nil || a.Call.Was != nil && len(changes) > 0:
		changes = slices.DeleteFunc(changes, func(c Change) bool { return said(c.Was) == said(c.Now) })
		if len(changes) == 0 {
			return none, Refuse("It is so already, and there is nothing to change.")
		}
	}
	req, err := a.Call.Request(ctx)
	if err != nil {
		return none, err
	}
	judged, err := plainly([]any{a.Call.Was, a.Judged})
	if err != nil {
		return none, err
	}
	sum := sha256.Sum256(judged)
	plan := module.PlanAnswer{
		Class: classes[class], To: Line(a.To, mostTo), Final: a.Final || a.Call.Op.Final, Account: a.Account, Notes: a.Notes,
		Money: a.Money, Changes: a.Changes, Judged: hex.EncodeToString(sum[:]),
		Writes: []module.PlanWrite{{As: a.Call.Op.As, Request: req, Answer: a.Answer}},
	}
	if !targetShape().MatchString(a.Account.ID) {
		plan.Account = module.PlanAccount{} // the whole connection then
	}
	if targetShape().MatchString(a.Target) {
		plan.Target = a.Target
	}
	if a.Changes != nil {
		return plan, nil
	}
	fields, more := Fields(changes)
	if more > 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d more fields stand in the request alone.", more))
	}
	plan.Changes = []module.PlanChange{{About: a.About, Fields: fields}}
	return plan, nil
}

// Fields are changes as an administrator reads them, as many as one [module.PlanChange] has room
// for, and how many are left out.
func Fields(changes []Change) (fields []module.PlanField, more int) {
	taken := map[string]bool{}
	for i, one := range changes {
		if i == mostFields {
			return fields, len(changes) - i
		}
		name := fieldName(one.Path)
		if name == "" || taken[name] {
			name = fmt.Sprintf("field_%d", i+1)
		}
		taken[name] = true
		fields = append(fields, module.PlanField{Name: name, Label: one.Path, Before: said(one.Was), After: said(one.Now)})
	}
	return fields, 0
}

// fieldName is a field's path as the engine takes a name: small letters, digits and single
// underscores. It is empty where nothing of the path can stand in one.
func fieldName(path string) string {
	var out strings.Builder
	apart := false
	for _, r := range path {
		switch letter := r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)); {
		case !letter:
			apart = out.Len() > 0
			continue
		case unicode.IsUpper(r):
			apart = out.Len() > 0
		}
		if out.Len() == 0 && unicode.IsDigit(r) {
			continue // a name begins with a letter
		}
		if apart {
			out.WriteByte('_')
		}
		apart = false
		out.WriteRune(unicode.ToLower(r))
	}
	name := out.String()
	return strings.Trim(name[:min(len(name), 40)], "_")
}
