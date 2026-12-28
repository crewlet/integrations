package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// Plan answers an agent's call of a tool that has `asks` in the definition: what the call
// would change, and the requests that do it. The engine shows that to an administrator,
// and sends the requests itself once they allow it. So the program only looks, and is
// refused a request that may change something.
//
// A [*Refused] says why the call can't be made, or that there is nothing to do.
type Plan func(ctx context.Context, run *Run, q PlanQuestion) (PlanAnswer, error)

// PlanQuestion is an agent's call of such a tool.
type PlanQuestion struct {
	Question

	// Tool is the tool's name in the definition.
	Tool string `json:"tool"`

	// Args are what the agent gave, as in [ToolQuestion.Args], with a [File] for each
	// argument of `kind: file`, and a list of them for one of `kind: files`. The reason that it
	// gives the administrator is not among them.
	Args json.RawMessage `json:"args"`

	Agent Caller `json:"agent"`
}

// PlanAnswer is what a call would change. Class, To and Writes have to be there, and
// Changes too unless the class is [ClassOperate].
//
// IT COMES OUT THE SAME FOR AS LONG AS NOTHING HAS CHANGED. The engine asks as the agent
// calls, whenever somebody opens the call, and twice more once it is allowed. Where one
// word is another by then, it sends nothing. So leave out of it
//
//   - the time, and anything random, such as the boundary that mime/multipart makes up
//     ([Multipart] makes one that stays the same);
//   - the order in which Go goes through a map: sort what you read out of one;
//   - what moves by itself, such as a counter of views.
//
// AN ADMINISTRATOR ALLOWS ALL OF IT BUT THE NOTES. What they should know, and what may
// have moved by the time they answer, is a note. The amounts of [Money] may move as well.
type PlanAnswer struct {
	// Class is what kind of call it is, up to the one under the tool's `asks`. One that is
	// of several kinds has the highest.
	Class Class `json:"class,omitempty"`

	// To is what the call does, as the middle of the question "May Ada … at Acme?": one
	// line of at most 160 characters, with no full stop or question mark at its end.
	To string `json:"to,omitempty"`

	// Final says that nobody can undo it. The administrator has to say that they know.
	Final bool `json:"final,omitempty"`

	// Account is what the call is made in, such as an app or an ad account. The engine
	// makes one allowed call at a time in it. Left out, it is the whole connection.
	Account PlanAccount `json:"account,omitzero"`

	// Money is what a call of [ClassSpend] adds to what its account can spend in a day. Such
	// a plan has to have it, and the Account too. No other plan has it.
	Money *Money `json:"money,omitempty"`

	// Target is the vendor's id for the one thing that changes, for the access log. It is
	// written as [PlanAccount.ID] is, and left out where there are several.
	Target string `json:"target,omitempty"`

	// Changes are what the administrator reads, 10 at the most. All of their words but the
	// Text are shown in one line, and cut where that is too long: a value after 2,000
	// characters, an excerpt after 1,000, a name after 200 and a label after 80. The
	// requests stand beside them whole.
	Changes []PlanChange `json:"changes,omitempty"`

	// Notes are what they should know besides: 10 at the most, each cut after 600 characters.
	Notes []string `json:"notes,omitempty"`

	// Judged is whatever else the plan rests on, as anything that encoding/json writes in
	// at most 64 KiB. Nobody reads it. It only has to be the same when the call is made.
	Judged any `json:"judged,omitempty"`

	// Each says that every write stands by itself, as ten replies do. Otherwise the first
	// that fails stops the rest.
	Each bool `json:"each,omitempty"`

	// Writes are the requests, in the order in which the engine sends them: 1 to 50, whose
	// addresses and bodies come to 256 KiB at the most. A later one can have an id that an
	// earlier one brings ([Brought]).
	Writes []PlanWrite `json:"-"`

	// Staged says that nothing takes effect before the last write: the others fill a draft at
	// the vendor, and the last one publishes it. Such a call was done or it was not. Where it
	// stops earlier, the engine tells the agent that nothing was changed. It goes with two
	// writes or more, and not with Each.
	Staged bool `json:"staged,omitempty"`

	// Undo throws away what the writes of a Staged plan began. The engine sends it where the
	// last write was not reached or was refused, and NOT WHERE THAT HAS NO ANSWER, since it may
	// have been done. The administrator reads it with the others. It has no Name, no Answer
	// and no file, and can have an id that a write brings. Leave it out where the vendor drops
	// a draft that nobody uses.
	Undo *PlanWrite `json:"-"`
}

// Class is what kind of call a plan is of. Each is above the ones before it.
type Class string

const (
	// ClassOperate is work that nobody outside the company sees and that costs nothing.
	// The engine asks nobody, and makes the call at once.
	ClassOperate Class = "operate"

	// ClassPublic is what customers or anybody else outside can see.
	ClassPublic Class = "public"

	// ClassSpend has to do with what an ad account can spend in a day, such as its budgets and
	// its bids. The company limits that ([Money]).
	ClassSpend Class = "spend"

	// ClassAdmin manages the account itself, such as its members and its keys, or costs money
	// that is no part of a day's, such as a refund.
	ClassAdmin Class = "admin"
)

// PlanAccount is what a call is made in.
type PlanAccount struct {
	// ID is the vendor's: at most 128 letters, digits and "_.:/-", of which the first is a
	// letter or a digit.
	ID string `json:"id"`

	// Name is what people call it.
	Name string `json:"name,omitempty"`
}

// Money is what a call adds to what its ad account can spend in a day. For each account the
// company limits what one call may add, and what a day may come to. The engine holds a plan to
// both: before it asks anybody, and again before it sends anything. It takes the amounts from
// here, and the program is not told the limits.
//
// AMOUNTS ARE MILLIONTHS OF THE CURRENCY: 5 EUR are 5_000_000. Work them out in whole numbers
// from the vendor's own text on, since a float64 loses some of them.
//
// WHAT AN ACCOUNT CAN SPEND IN A DAY is the budgets of all its campaigns that are switched on
// and have not ended, also of those that show no ads right now: a daily budget as it is, one
// that several of them share once, and one for a whole campaign as what is left of it over the
// days that are left, rounded up.
//
// Others work in the account too, so by the time the call is made Daily may be another, and
// Adds less than the administrator allowed. It may not be more, and Currency has to be the same.
type Money struct {
	// Currency is the account's own as the vendor has it now: three capital letters.
	Currency string `json:"currency"`

	// Adds is what the call adds to a day. It is 0 for one that adds nothing, such as a bid,
	// and below 0 for one that takes something off.
	Adds int64 `json:"adds,string"`

	// Daily is what the account can spend in a day without the call.
	Daily int64 `json:"daily,string"`

	// Serves says that the vendor shows the account's ads. Where it does not, State is the
	// vendor's word for why, and the engine refuses the call.
	Serves bool   `json:"serves"`
	State  string `json:"state"`
}

// PlanChange is one thing that a call changes.
type PlanChange struct {
	// About is which one, in words, such as "Version 2.1". It can't be empty.
	About string `json:"about"`

	// To is what becomes of it, as [PlanAnswer.To] is written, where that differs from one
	// change to the next.
	To string `json:"to,omitempty"`

	// Fields are the values that change, 40 at the most.
	Fields []PlanField `json:"fields,omitempty"`

	// Text is what is published, all of it, in at most 64 KiB: it is never cut. The text
	// that it takes the place of is a field with a Before alone.
	Text string `json:"text,omitempty"`

	// AtMost is how many Unicode characters the vendor takes of the Text. Leave it out where
	// the vendor counts in another way. A plan with a longer Text is not taken, so refuse
	// the call yourself where it is too long ([Refused]): the agent then reads why.
	AtMost int `json:"at_most,omitempty"`

	// Answers is what the text replies to.
	Answers PlanQuote `json:"answers,omitzero"`
}

// PlanField is one value that changes.
type PlanField struct {
	// Name is written as those in the definition are: small letters and digits with single
	// underscores between them, a letter first, and at most 40 characters. Label is what a
	// person reads instead, where the name does not say it well.
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`

	// Before is what it is, and After what it will be. Each is empty where there is none.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// PlanQuote is what somebody else wrote, such as a customer's review.
type PlanQuote struct {
	Excerpt string `json:"excerpt,omitempty"`
	Rating  int    `json:"rating,omitempty"`

	// Author is shown to the administrator and to nobody else. So name them nowhere else in
	// the plan.
	Author string `json:"author,omitempty"`
}

// PlanWrite is one request of a plan.
type PlanWrite struct {
	// Name is what the later writes call it by, to have what it brings ([Brought]). It is
	// written as [PlanField.Name] is, and only one that they need has it.
	Name string

	// To is what it does, as [PlanAnswer.To] is written. Only one that is alone can leave
	// it out.
	To string

	// As is which of the definition's auths signs it, or [Nobody], as in [Run.HTTP]. One
	// that signs with an agent's own signs as the agent who calls.
	As string

	// Where is what it is signed for, where that auth has `where` in the definition, as in
	// [Run.HTTPFor]. An administrator reads it beside the request.
	Where map[string]string

	// Request is made as one for [Run.HTTP] is, with a body of JSON or of anything else,
	// and THE PROGRAM DOES NOT SEND IT. It keeps nothing ([Keep]) and holds no [Secret]. Its
	// body, and no other, may have a file that the agent gave ([FileBytes]). Its address and
	// its body may have an id that an earlier write brings ([Brought]).
	Request *http.Request

	// Answer is what the agent reads of the vendor's answer: the path to each value by a
	// name for it, such as {"id": "data.id"}, and the name is written as [PlanField.Name]
	// is. A path to every item of a list ("items[].id") brings all of them, and one to an
	// object or to a whole list brings nothing. Without an Answer the agent reads that it
	// was done.
	Answer map[string]string
}

// planned is an answer as the engine reads it.
type planned struct {
	PlanAnswer
	Writes []write `json:"writes,omitempty"`
	Undo   *write  `json:"undo,omitempty"`
}

// write is one request of a plan as the engine reads it.
type write struct {
	Name string `json:"name,omitempty"`
	To   string `json:"to,omitempty"`
	request
	Answer map[string]string `json:"answer,omitempty"`
}

func (a PlanAnswer) planned() (planned, error) {
	out := planned{PlanAnswer: a}
	for i, w := range a.Writes {
		r, err := w.write()
		if err != nil {
			return planned{}, fmt.Errorf("write %d of the plan: %w", i+1, err)
		}
		out.Writes = append(out.Writes, r)
	}
	if a.Undo != nil {
		r, err := a.Undo.write()
		if err != nil {
			return planned{}, fmt.Errorf("the undo of the plan: %w", err)
		}
		out.Undo = &r
	}
	return out, nil
}

func (w PlanWrite) write() (write, error) {
	r, err := w.request()
	if err != nil {
		return write{}, err
	}
	return write{Name: w.Name, To: w.To, request: r, Answer: w.Answer}, nil
}

// request is the write's as the engine reads it. What a request of the program's own may
// do and one of a plan's may not is an error here, or it would be lost on the way.
func (w PlanWrite) request() (request, error) {
	switch {
	case w.Request == nil || w.Request.URL == nil:
		return request{}, errors.New("it has no Request, or one without an address")
	case w.Request.Context().Value(keptKey{}) != nil:
		return request{}, errors.New("its Request is to keep what the answer brings, and the engine keeps nothing for a plan")
	}
	req := *w.Request
	if req.GetBody != nil {
		// So the body is there for a request that the program has sent before, as to try it
		// out, and for one that stands in two writes.
		var err error
		if req.Body, err = req.GetBody(); err != nil {
			return request{}, err
		}
	}
	r, err := requestOf(&req, w.As, w.Where)
	if err != nil {
		return request{}, err
	}
	if slices.ContainsFunc(r.Body, func(part any) bool { _, is := part.(told); return is }) {
		return request{}, errors.New("its Request holds a Secret, and the engine writes none into a plan")
	}
	return r, nil
}
