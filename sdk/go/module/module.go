package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"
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

	// Tools answer an agent's calls, each by its name under `tools`.
	Tools map[string]Tool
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
		Do    string    `json:"do"`
		Until time.Time `json:"until"`
	}
	if err = json.Unmarshal(question, &asked); err != nil {
		return fmt.Errorf("reading the question: %w", err)
	}
	if !asked.Until.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, asked.Until.Add(-spare(time.Until(asked.Until))))
		defer cancel()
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
		if p.Company == nil {
			break
		}
		return ask(ctx, run, question, func(ctx context.Context, run *Run, q CompanyQuestion) (any, error) {
			answer, err := p.Company(ctx, run, q)
			return &struct {
				CompanyAnswer
				refusal
			}{CompanyAnswer: answer}, err
		})
	case "tool":
		return ask(ctx, run, question, func(ctx context.Context, run *Run, q ToolQuestion) (any, error) {
			tool := p.Tools[q.Tool]
			if tool == nil {
				return nil, fmt.Errorf("the program has no tool %q", q.Tool)
			}
			output, err := tool(ctx, run, q)
			return &struct {
				Output any `json:"output,omitempty"`
				refusal
			}{Output: output}, err
		})
	}
	return nil, fmt.Errorf("the program has no answer to %q", do)
}

// refusal is the part that every answer has.
type refusal struct {
	Refused *Refused `json:"refused,omitempty"`
}

func (r *refusal) refuse(why *Refused) { r.Refused = why }

// ask reads the question for its handler, and writes its answer down.
func ask[Q any](ctx context.Context, run *Run, question json.RawMessage, handler func(context.Context, *Run, Q) (any, error)) ([]byte, error) {
	var q Q
	if err := json.Unmarshal(question, &q); err != nil {
		return nil, fmt.Errorf("reading the question: %w", err)
	}
	answer, err := handler(ctx, run, q)
	if err != nil {
		refused, ok := errors.AsType[*Refused](err)
		if !ok {
			return nil, err
		}
		answer.(interface{ refuse(*Refused) }).refuse(refused)
	}
	return encode(answer)
}
