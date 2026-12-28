package ads

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// accounts lists the agent's ad accounts, looked up anew.
func accounts(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	if len(q.Agent.Scope) == 0 {
		return nil, growth.Refuse("You have no ad account. An administrator gives you one on the Agents tab.")
	}
	d := &desk{client: run.HTTP(signed)}
	all, err := d.walk(ctx, run, q.Question, q.Agent.Agent, q.Agent.Scope)
	if err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	var out strings.Builder
	for _, id := range q.Agent.Scope {
		a, there := all[id]
		if !there {
			fmt.Fprintf(&out, "%s | your account is not in it yet, and an administrator sees on the Agents tab what to do\n", id)
			continue
		}
		parts := []string{id, growth.Line(cmp.Or(a.Name, "no name"), 120)}
		for _, part := range []string{a.Currency, a.Zone, a.Status} {
			if part != "" {
				parts = append(parts, part)
			}
		}
		if a.Manager {
			parts = append(parts, "a manager account, which holds others and has no campaigns")
		}
		if a.Through != id {
			parts = append(parts, "in the manager account "+growth.Line(a.In, 120)+" ("+a.Through+")")
		}
		fmt.Fprintln(&out, strings.Join(parts, " | "))
	}
	return out.String(), nil
}

const (
	usualRows = 200
	mostRows  = 1000

	// mostFrom is as far as a query is read. Google has 10,000 rows in a page, and gives none
	// that begins in the middle.
	mostFrom = 10_000
)

// query runs a GAQL query and is its rows as a table.
func query(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Account string  `json:"account"`
		Query   string  `json:"query"`
		Limit   float64 `json:"limit"`
		From    float64 `json:"from"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	from, limit := int(a.From), cmp.Or(int(a.Limit), usualRows)
	switch {
	case limit < 1 || limit > mostRows:
		return nil, growth.Refuse("limit is 1 to %d.", mostRows)
	case from < 0 || from+limit > mostFrom:
		return nil, growth.Refuse("A query is read up to row %d. Ask for less with WHERE, or for other rows with ORDER BY.", mostFrom)
	}
	text, own := bounded(a.Query, from+limit+1)
	d, call, err := callIn(ctx, run, q.Question, q.Agent, searches, map[string]string{"customersId": a.Account}, map[string]any{"query": text})
	if err != nil {
		return nil, err
	}
	var got rows
	if err = growth.Make(ctx, d.client, call, &got); err != nil {
		return nil, told(ctx, run, q.Agent.Agent, err)
	}
	return got.table(from, limit, own), nil
}

// bounded is a query that Google answers with that many rows at the most, and whether it had a
// lower LIMIT of its own. An answer that is cut here would have been read whole.
func bounded(query string, most int) (string, bool) {
	query = strings.TrimRight(strings.TrimSpace(query), ";")
	words := outside(query)
	end := len(query)
	if i := slices.IndexFunc(words, func(w word) bool { return strings.EqualFold(w.text, "PARAMETERS") }); i >= 0 {
		end, words = words[i].at, words[:i]
	}
	i := slices.IndexFunc(words, func(w word) bool { return strings.EqualFold(w.text, "LIMIT") })
	if i < 0 {
		return fmt.Sprintf("%s LIMIT %d %s", strings.TrimSpace(query[:end]), most, query[end:]), false
	}
	if i+1 < len(words) {
		if n, err := strconv.Atoi(words[i+1].text); err == nil && n > most {
			return query[:words[i+1].at] + strconv.Itoa(most) + query[words[i+1].at+len(words[i+1].text):], false
		}
	}
	return query, true
}

// word is one of a query, and where it begins.
type word struct {
	text string
	at   int
}

// outside are the words of a query that stand in no quotes.
func outside(query string) []word {
	var out []word
	var quote rune
	begin, escaped := -1, false
	for i, r := range query + " " {
		plain := quote == 0 && r != '\'' && r != '"' && !unicode.IsSpace(r)
		switch {
		case plain && begin < 0:
			begin = i
		case !plain && begin >= 0:
			out = append(out, word{query[begin:i], begin})
			begin = -1
		}
		switch {
		case escaped:
			escaped = false
		case quote != 0 && r == '\\':
			escaped = true
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '\'' || r == '"'):
			quote = r
		}
	}
	return out
}

// table is the rows from there on as an agent reads them. own says that the query has a LIMIT
// itself, and so that there may be more than it lets through.
func (r rows) table(from, limit int, own bool) string {
	if from >= len(r.Results) {
		return pick(from == 0, "Google has no rows for this.\n", fmt.Sprintf("There is nothing from row %d on: the query has %d.\n", from, len(r.Results)))
	}
	var fields []string
	for _, f := range strings.Split(r.Fields, ",") {
		if f != "" {
			fields = append(fields, snake(f))
		}
	}
	var out strings.Builder
	fmt.Fprintln(&out, strings.Join(fields, " | "))
	last := min(from+limit, len(r.Results))
	for _, row := range r.Results[from:last] {
		in := object(snaked(row))
		cells := make([]string, len(fields))
		for i, f := range fields {
			cells[i] = growth.Line(shown(lookup(in, f)), 500)
		}
		fmt.Fprintln(&out, strings.Join(cells, " | "))
	}
	switch {
	case last < len(r.Results):
		fmt.Fprintf(&out, "These are rows %d to %d, and there are more: go on with from %d.\n", from+1, last, last)
	case own:
		fmt.Fprintf(&out, "These are all %d that the query's LIMIT lets through.\n", len(r.Results))
	}
	return out.String()
}

// readTool makes any call that only reads.
func readTool(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	if err != nil {
		return nil, err
	}
	d, err := deskOf(ctx, run, q.Question, q.Agent)
	if err != nil {
		return nil, err
	}
	if _, err = d.hold(call, q.Agent.Scope); err != nil {
		return nil, err
	}
	r := growth.Reading{Call: call, From: a.From, Told: func(err error) error { return told(ctx, run, q.Agent.Agent, err) }}
	if call.Op.ID == listed {
		r.Cut = cut(q.Agent.Scope)
	}
	return catalog.Read(ctx, run, r)
}

// cut leaves the agent's own ad accounts in the list of all that its account gets in to.
func cut(scope []string) func(any) (any, error) {
	return func(answer any) (any, error) {
		in := object(answer)
		kept := []any{}
		for _, name := range list(in["resourceNames"]) {
			if slices.Contains(scope, strings.TrimPrefix(str(name), "customers/")) {
				kept = append(kept, name)
			}
		}
		return map[string]any{"resourceNames": kept}, nil
	}
}

// callIn is a call of the module's own in one of the agent's ad accounts.
func callIn(ctx context.Context, run *module.Run, q module.Question, a module.Caller, id string, path map[string]string, body map[string]any) (*desk, *growth.Call, error) {
	call, err := catalog.New(id, path, nil, body)
	if err != nil {
		return nil, nil, err
	}
	d, err := deskOf(ctx, run, q, a)
	if err != nil {
		return nil, nil, err
	}
	_, err = d.hold(call, a.Scope)
	return d, call, err
}

// hold keeps a call to the agent's ad accounts, says which it acts in, and gives it the way there.
// A call that names no account, such as one for a list of countries, acts in none.
func (d *desk) hold(call *growth.Call, scope []string) (string, error) {
	id := call.Path["customersId"]
	if named := call.Field("customerId"); named != nil {
		in, is := named.(string)
		if !is || !account().MatchString("customers/"+in) || id != "" && in != id {
			return "", growth.Refuse("The body's customerId is the ad account that the call acts in, as a text of digits, and %q is not.", growth.Line(shown(named), 40))
		}
		id = in
	}
	for _, one := range namesIn(call.Body, "") {
		if owner := ownerOf(one.name); owner != id && one.path != joins[call.Op.ID] {
			return "", growth.Refuse("The body names %s, which is not in the ad account that the call acts in (%s).", growth.Line(one.name, 120), cmp.Or(id, "none"))
		}
	}
	switch {
	case id == "":
		return "", nil
	case !slices.Contains(scope, id):
		return "", growth.Refuse("The ad account %s is not one of yours, which are %s.", growth.Line(id, 40), strings.Join(scope, ", "))
	case d.ways.To[id].Through == "":
		return "", growth.Refuse("Your account is not in the ad account %s yet. An administrator sees on the Agents tab what to do.", id)
	}
	call.Header = http.Header{"Login-Customer-Id": {d.ways.To[id].Through}}
	return id, nil
}
