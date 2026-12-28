package module

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"
	"slices"
	"time"
)

// version is the protocol this package speaks, which a definition names under
// `program.protocol`.
const version = 1

// Program is what a program answers: a handler for each question that its definition
// hands it with `by: program`. A question without a handler is a failure.
type Program struct {
	// Company looks at what the company gave, for `company.check`.
	Company func(ctx context.Context, run *Run, q CompanyQuestion) (CompanyAnswer, error)

	// Draw writes the text that a person runs at the vendor to answer one of the company's
	// settings, for each `run` in `company.settings`. It sends no request.
	Draw func(ctx context.Context, run *Run, q DrawQuestion) (DrawAnswer, error)

	// Webhook keeps the webhook that brings the vendor's events, for `webhook.register`.
	Webhook func(ctx context.Context, run *Run, q WebhookQuestion) (WebhookAnswer, error)

	// Missed reads what the vendor tried to deliver, for `webhook.missed`, and Resend has it
	// send one of those once more.
	Missed func(ctx context.Context, run *Run, q MissedQuestion) ([]Try, error)
	Resend func(ctx context.Context, run *Run, q ResendQuestion) (ResendAnswer, error)

	// Fetch looks up what an event leaves out, for `fetch` in one of `webhook.events`.
	Fetch func(ctx context.Context, run *Run, q FetchQuestion) (FetchAnswer, error)

	// Accounts reads what each agent has at the vendor: for `agent.check`, where a person
	// makes an agent's account, and for `agent.access`, where Change does.
	Accounts func(ctx context.Context, run *Run, q AccountsQuestion) (AccountsAnswer, error)

	// Options says what an agent can be given now, where `agent.access` has a scope,
	// grants, or levels that the program gives or lists, and which ad accounts the company
	// can set limits for, where the definition has `spend`.
	Options func(ctx context.Context, run *Run, q OptionsQuestion) (OptionsAnswer, error)

	// Change makes one step of a change to an agent's account, for `agent.access`.
	Change func(ctx context.Context, run *Run, q ChangeQuestion) (ChangeAnswer, error)

	// Trip says where a person goes on one of `agent.access.trips`, and changes nothing.
	// TripBack sees to what they come back with.
	Trip     func(ctx context.Context, run *Run, q TripQuestion) (TripAnswer, error)
	TripBack func(ctx context.Context, run *Run, q TripBackQuestion) (TripBackAnswer, error)

	// Checks read one thing at the vendor each, by their names under `checks`.
	Checks map[string]Check

	// Atlas reads what the company has at the vendor, by the names under `atlas.parts`.
	Atlas map[string]AtlasPart

	// Tools answer an agent's calls, each by its name under `tools`.
	Tools map[string]Tool

	// Plans answer the calls that an administrator may have to allow, each by the name of
	// its tool. One that has `asks` in the definition has its handler here, and none in Tools.
	Plans map[string]Plan

	// ChatThread reads what was said in a thread of the company's chat, for
	// `jobs.chat.thread`. The agent that is shown it waits meanwhile, five seconds at the most.
	ChatThread func(ctx context.Context, run *Run, q ChatThreadQuestion) (ChatThreadAnswer, error)

	// TrackerProjects says which of these projects the tracker has, by their keys, for
	// `jobs.tracker: {by: program}`. One that it leaves out is a problem that a person puts
	// right, so an error is better than a list that may lack some.
	TrackerProjects func(ctx context.Context, run *Run, q ProjectsQuestion) ([]string, error)

	// Knowledge answers for the company's pages, for `jobs.knowledge`.
	Knowledge Knowledge

	// Code answers for the company's code, for `jobs.code_host`.
	Code Code

	// Products answer about the definition's `products`, each by its name: a question about
	// one goes to its program here, and to none of the handlers above. One whose file hands
	// the program nothing needs none, and none has products itself.
	Products map[string]Program
}

// memory is how much Go may hold before it collects harder. A program has 64 MiB in all,
// and one that asks for more is ended. A list of 7.7 MB took 16 MiB beside this while it
// was read, and with no such limit it took more than the 64.
const memory = 32 << 20

// Serve answers the question the engine started this program with. It is all there is in
// a program's main.
//
// Standard output is the engine's, so what anything prints there goes to standard error.
func Serve(p Program) {
	in, out := os.Stdin, os.Stdout
	os.Stdout = os.Stderr
	debug.SetMemoryLimit(memory)
	t := newTalk(in, out)
	slog.SetDefault((&Run{talk: t}).Log())
	if err := p.answer(context.Background(), t); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Answer answers one question, as [Serve] does, with in for the program's standard input
// and out for its standard output. Its error is a conversation that broke off: whatever a
// handler returns is an answer.
func (p Program) Answer(ctx context.Context, in io.Reader, out io.Writer) error {
	return p.answer(ctx, newTalk(in, out))
}

func (p Program) answer(ctx context.Context, t *talk) error {
	question, err := t.question()
	if err != nil {
		return err
	}
	var asked struct {
		Do      string    `json:"do"`
		Product string    `json:"product"`
		Until   time.Time `json:"until"`
	}
	if err = json.Unmarshal(question, &asked); err != nil {
		return fmt.Errorf("reading the question: %w", err)
	}
	if !asked.Until.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, asked.Until.Add(-spare(time.Until(asked.Until))))
		defer cancel()
	}
	if asked.Product != "" {
		product, has := p.Products[asked.Product]
		if !has {
			return t.finish(nil, fmt.Errorf("the program has no product %q", asked.Product))
		}
		p = product
	}
	answer, err := p.ask(ctx, &Run{talk: t, over: ctx.Done()}, asked.Do, question)
	return t.finish(answer, err)
}

// spare is what is left of a run's time for its answer once its handler has to stop: a
// tenth, and five seconds at the most.
func spare(left time.Duration) time.Duration { return max(0, min(left/10, 5*time.Second)) }

// ask has the question's handler answer it.
func (p Program) ask(ctx context.Context, run *Run, do string, question json.RawMessage) ([]byte, error) {
	switch do {
	case "company":
		return ask(ctx, run, do, question, p.Company)
	case "draw":
		return ask(ctx, run, do, question, orRefuses(p.Draw))
	case "webhook":
		return ask(ctx, run, do, question, p.Webhook)
	case "missed":
		if p.Missed == nil {
			break
		}
		return ask(ctx, run, do, question, func(ctx context.Context, run *Run, q MissedQuestion) (answer struct {
			Tries []Try `json:"tries"`
		}, err error) {
			if answer.Tries, err = p.Missed(ctx, run, q); answer.Tries == nil {
				answer.Tries = []Try{} // an empty log, which an answer without any is not
			}
			return answer, err
		})
	case "resend":
		return ask(ctx, run, do, question, p.Resend)
	case "accounts":
		return ask(ctx, run, do, question, p.Accounts)
	case "options":
		return ask(ctx, run, do, question, p.Options)
	case "change":
		if p.Change == nil {
			break
		}
		return ask(ctx, run, do, question, func(ctx context.Context, run *Run, q ChangeQuestion) (changed, error) {
			answer, err := p.Change(ctx, run, q)
			return answer.changed(), err
		})
	case "trip":
		return ask(ctx, run, do, question, orRefuses(p.Trip))
	case "trip_back":
		return ask(ctx, run, do, question, orRefuses(p.TripBack))
	case "check":
		return ask(ctx, run, do, question, func(ctx context.Context, run *Run, q CheckQuestion) (CheckAnswer, error) {
			read := p.Checks[q.Check].Read
			if read == nil {
				return CheckAnswer{}, fmt.Errorf("the program has no check %q", q.Check)
			}
			answer, err := read(ctx, run, q)
			if answer.Values == nil {
				answer.Values = map[string]string{} // nothing is there, and that is said
			}
			return answer, err
		})
	case "check_holds":
		return ask(ctx, run, do, question, func(ctx context.Context, run *Run, q HoldsQuestion) (answer struct {
			Holds bool `json:"holds"`
		}, err error) {
			holds := p.Checks[q.Check].Holds
			if holds == nil {
				return answer, fmt.Errorf("the program can't say whether the check %q may be made", q.Check)
			}
			answer.Holds, err = holds(ctx, run, q)
			return answer, err
		})
	case "atlas":
		return ask(ctx, run, do, question, p.part)
	case "tool":
		return ask(ctx, run, do, question, func(ctx context.Context, run *Run, q ToolQuestion) (answer struct {
			Output any `json:"output,omitempty"`
		}, err error) {
			tool := p.Tools[q.Tool]
			if tool == nil {
				return answer, fmt.Errorf("the program has no tool %q", q.Tool)
			}
			answer.Output, err = tool(ctx, run, q)
			return answer, err
		})
	case "plan":
		return ask(ctx, run, do, question, func(ctx context.Context, run *Run, q PlanQuestion) (planned, error) {
			plan := p.Plans[q.Tool]
			if plan == nil {
				return planned{}, fmt.Errorf("the program has no plan for the tool %q", q.Tool)
			}
			answer, err := plan(ctx, run, q)
			if err != nil {
				return planned{}, err // nothing of a plan stands beside a refusal
			}
			return answer.planned()
		})
	case "fetch":
		return ask(ctx, run, do, question, orRefuses(p.Fetch))
	case "chat_thread":
		return ask(ctx, run, do, question, orRefuses(p.ChatThread))
	case "tracker_projects":
		return ask(ctx, run, do, question, listed("projects", p.TrackerProjects))
	case "knowledge_search", "knowledge_pages", "knowledge_read", "knowledge_spaces", "knowledge_write", "knowledge_delete":
		return p.Knowledge.ask(ctx, run, do, question)
	}
	return p.Code.ask(ctx, run, do, question)
}

// part is one part of the atlas as the engine reads it: what is there, or how much more
// than can be read.
type part struct {
	Entries []Entry  `json:"entries,omitzero"`
	Unread  []Target `json:"unread,omitempty"`
	More    bool     `json:"more,omitempty"`
	Over    int      `json:"over,omitempty"`
}

func (p Program) part(ctx context.Context, run *Run, q AtlasQuestion) (part, error) {
	read := p.Atlas[q.Part]
	if read == nil {
		return part{}, fmt.Errorf("the program has no part %q of the atlas", q.Part)
	}
	answer, err := read(ctx, run, q)
	if over, ok := errors.AsType[TooMany](err); ok && over > 0 {
		return part{Over: int(over)}, nil
	}
	if answer.Entries == nil && err == nil {
		answer.Entries = []Entry{} // an empty part, which an answer without any is not
	}
	return part{Entries: answer.Entries, Unread: answer.Unread, More: answer.More}, err
}

// orRefuses is handler with nothing of its answer beside a refusal, for a question whose answer
// is then of no use to anybody.
func orRefuses[Q, A any](handler func(context.Context, *Run, Q) (A, error)) func(context.Context, *Run, Q) (A, error) {
	if handler == nil {
		return nil
	}
	return func(ctx context.Context, run *Run, q Q) (A, error) {
		answer, err := handler(ctx, run, q)
		if err != nil {
			return *new(A), err
		}
		return answer, nil
	}
}

// ask reads the question for its handler, and writes its answer down. A refusal stands
// beside what else the answer says.
func ask[Q, A any](
	ctx context.Context, run *Run, do string, question json.RawMessage, handler func(context.Context, *Run, Q) (A, error),
) ([]byte, error) {
	if handler == nil {
		return nil, fmt.Errorf("the program has no answer to %q", do)
	}
	var q Q
	if err := json.Unmarshal(question, &q); err != nil {
		return nil, fmt.Errorf("reading the question: %w", err)
	}
	answer, err := handler(ctx, run, q)
	refused, isRefusal := errors.AsType[*Refused](err)
	if err != nil && !isRefusal {
		return nil, err
	}
	text, err := encode(answer)
	if err != nil || !isRefusal {
		return text, err
	}
	why, err := encode(refused)
	if err != nil {
		return nil, err
	}
	said := bytes.TrimSuffix(text, []byte("}"))
	if len(said) > len("{") {
		said = append(said, ',')
	}
	return slices.Concat(said, []byte(`"refused":`), why, []byte("}")), nil
}
