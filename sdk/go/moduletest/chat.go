package moduletest

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The bounds of a question about a thread, and of its answer. An agent begins its work after
// it, so the time is short.
const (
	threadWithin = 5 * time.Second
	mostMessages = 100
	maxMessage   = 1 << 16 // one message's, in characters
)

// chat is an app that is the company's chat.
type chat struct{ Thread struct{ By string } }

// threads is whether its program hands over what was said in a thread.
func (c *chat) threads() bool { return c != nil && c.Thread.By == byProgram }

// ChatThread asks what was said in the thread under a message of a channel, as the agent
// that was woken there.
func (e *Engine) ChatThread(agent, channel, thread string) (module.ChatThreadAnswer, error) {
	e.t.Helper()
	switch {
	case !e.def.Jobs.Chat.threads():
		return module.ChatThreadAnswer{}, errors.New("jobs.chat.thread is not by: program, so the engine does not ask for it")
	case channel == "" || thread == "":
		return module.ChatThreadAnswer{}, errors.New("the engine asks for the thread under one message of a channel, and always names both")
	}
	if _, err := e.turnedOn(agent); err != nil {
		return module.ChatThreadAnswer{}, err
	}
	about, err := e.about(agent)
	if err != nil {
		return module.ChatThreadAnswer{}, err
	}
	r := &run{Engine: e, do: "chat_thread", about: []string{agent}, within: threadWithin, memory: &e.memory}
	var answer struct {
		module.ChatThreadAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err = r.ask(map[string]any{"agent": about, "channel": channel, "thread": thread, "most": mostMessages}, &answer); err != nil {
		return module.ChatThreadAnswer{}, err
	}
	if answer.Refused != nil {
		return module.ChatThreadAnswer{}, e.refused(answer.Refused)
	}
	if err = e.takesThread(&answer.ChatThreadAnswer); err != nil {
		return module.ChatThreadAnswer{}, untaken("%w", err)
	}
	if len(answer.Messages) > 0 && !slices.ContainsFunc(answer.Messages, func(m module.ChatMessage) bool { return m.ID == thread }) {
		e.t.Logf("none of these messages has the id %q, so the agent is told that the one they are under is gone", thread)
	}
	return answer.ChatThreadAnswer, nil
}

func (e *Engine) takesThread(c *module.ChatThreadAnswer) error {
	switch {
	case len(c.Messages) > mostMessages:
		return fmt.Errorf("it has %d messages, and was asked for %d: keep the first and the newest, and count the others as older", len(c.Messages), mostMessages)
	case c.Older < 0:
		return errors.New("it leaves out fewer than no messages")
	}
	for i := range c.Messages {
		m := &c.Messages[i]
		m.Name = e.shown(m.Name, maxTitle)
		switch {
		case !isName(m.ID):
			return fmt.Errorf("it has a message whose id is %.120q", m.ID)
		case m.By != "" && !isName(m.By), m.By == "" && m.Name == "":
			return fmt.Errorf("the message %s does not say who wrote it: by, the account, or name where none did", m.ID)
		case len([]rune(m.Text)) > maxMessage:
			return fmt.Errorf("the message %s has %d characters, and the most is %d", m.ID, len([]rune(m.Text)), maxMessage)
		case len(m.Files) > maxOf:
			return fmt.Errorf("the message %s has %d files, and the most is %d", m.ID, len(m.Files), maxOf)
		}
		for i := range m.Files {
			m.Files[i] = e.shown(m.Files[i], maxFact)
		}
	}
	return nil
}
