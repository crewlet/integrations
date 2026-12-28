package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// policy is who may do what on a project or an account. What a change does not touch is written
// back as it was read, the audit settings among it.
type policy struct {
	Version  int             `json:"version,omitempty"`
	Bindings []binding       `json:"bindings,omitempty"`
	Etag     string          `json:"etag,omitempty"`
	Audits   json.RawMessage `json:"auditConfigs,omitempty"`
}

type binding struct {
	Role      string     `json:"role"`
	Members   []string   `json:"members"`
	Condition *condition `json:"condition,omitempty"`
}

type condition struct {
	Title      string `json:"title,omitempty"`
	About      string `json:"description,omitempty"`
	Expression string `json:"expression"`
}

// held is the roles that a policy gives somebody, those under a condition apart.
func (p policy) held(who string) (plain, conditional []string) {
	for _, b := range p.Bindings {
		switch {
		case !slices.Contains(b.Members, who):
		case b.Condition == nil:
			plain = append(plain, b.Role)
		default:
			conditional = append(conditional, b.Role)
		}
	}
	return tidy(plain), tidy(conditional)
}

// all is the same, whatever the condition.
func (p policy) all(who string) []string {
	plain, conditional := p.held(who)
	return tidy(append(plain, conditional...))
}

// give puts somebody in the binding of each role that has no condition, and out of those that
// have one. It says whether that changed anything.
func (p *policy) give(who string, roles []string) bool {
	changed := p.drop(who, func(b binding) bool { return b.Condition != nil && slices.Contains(roles, b.Role) })
	for _, r := range roles {
		i := slices.IndexFunc(p.Bindings, func(b binding) bool { return b.Role == r && b.Condition == nil })
		switch {
		case i < 0:
			p.Bindings, changed = append(p.Bindings, binding{Role: r, Members: []string{who}}), true
		case !slices.Contains(p.Bindings[i].Members, who):
			p.Bindings[i].Members, changed = append(p.Bindings[i].Members, who), true
		}
	}
	return changed
}

// take puts somebody out of every binding of the roles.
func (p *policy) take(who string, roles []string) bool {
	return p.drop(who, func(b binding) bool { return slices.Contains(roles, b.Role) })
}

func (p *policy) drop(who string, of func(binding) bool) bool {
	changed := false
	var left []binding
	for _, b := range p.Bindings {
		if of(b) && slices.Contains(b.Members, who) {
			b.Members, changed = without(b.Members, []string{who}), true
			if len(b.Members) == 0 {
				continue
			}
		}
		left = append(left, b)
	}
	p.Bindings = left
	return changed
}

// A condition of the provisioner's is read as a list of roles in this one shape alone. One that
// says anything more, such as `|| true`, could let it give any role.
var (
	onlyRoles = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^api\.getAttribute\(\s*'iam\.googleapis\.com/modifiedGrantsByRole'\s*,\s*\[\s*\]\s*\)\.hasOnly\(\s*\[([^\]]*)\]\s*\)$`)
	})
	oneRole = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(?:'([^'\\]+)'|"([^"\\]+)")$`) })
)

// onlyThese is the condition that lets the provisioner change the bindings of these roles alone.
func onlyThese(roles []string) string {
	return "api.getAttribute('iam.googleapis.com/modifiedGrantsByRole', []).hasOnly(['" + strings.Join(roles, "', '") + "'])"
}

// rolesOf are the roles that such a condition lists, and whether it is one.
func rolesOf(expression string) ([]string, bool) {
	m := onlyRoles().FindStringSubmatch(strings.TrimSpace(expression))
	if m == nil {
		return nil, false
	}
	var all []string
	for one := range strings.SplitSeq(m[1], ",") {
		if one = strings.TrimSpace(one); one == "" {
			continue
		}
		q := oneRole().FindStringSubmatch(one)
		if q == nil {
			return nil, false
		}
		all = append(all, q[1]+q[2])
	}
	return tidy(all), true
}

func (g google) projectPolicy(ctx context.Context, project string) (policy, error) {
	var p policy
	// Version 3 is the one that has the conditions.
	err := g.post(ctx, projectsAPI+project+":getIamPolicy", map[string]any{"options": map[string]int{"requestedPolicyVersion": 3}}, &p)
	return p, err
}

func (g google) accountPolicy(ctx context.Context, email string) (policy, error) {
	var p policy
	err := g.post(ctx, g.accountURL(email)+":getIamPolicy", map[string]any{}, &p)
	return p, err
}

// changeProject reads a project's policy, changes it and writes it back, and says whether there
// was anything to change.
//
// ALWAYS VERSION 3, WITH THE ETAG THAT WAS READ: a policy written without the version loses every
// condition in it, those that hold the provisioner among them.
func (g google) changeProject(ctx context.Context, project string, does func(*policy) bool) (bool, error) {
	return edit("the project "+project, func() (policy, error) { return g.projectPolicy(ctx, project) }, does, func(p policy) error {
		p.Version = 3
		return g.post(ctx, projectsAPI+project+":setIamPolicy", map[string]any{"policy": p}, nil)
	})
}

func (g google) changeAccount(ctx context.Context, email string, does func(*policy) bool) (bool, error) {
	return edit(email, func() (policy, error) { return g.accountPolicy(ctx, email) }, does, func(p policy) error {
		return g.post(ctx, g.accountURL(email)+":setIamPolicy", map[string]any{"policy": p}, nil)
	})
}

// writes is how often a policy is read again because somebody else wrote it in the meantime.
const writes = 5

func edit(what string, read func() (policy, error), does func(*policy) bool, write func(policy) error) (bool, error) {
	for range writes {
		p, err := read()
		if err != nil || !does(&p) {
			return false, err
		}
		err = write(p)
		if f, ok := asFault(err); ok && f.status == http.StatusConflict {
			continue
		}
		return err == nil, err
	}
	return false, fmt.Errorf("the policy of %s was changed by somebody else each of the %d times that it was written", what, writes)
}
