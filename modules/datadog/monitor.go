package main

import (
	"context"
	"fmt"
	"strconv"

	"github.com/crewlet/integrations/sdk/go/module"
)

// monitorState reads the state of one monitor. One that Datadog does not have has none.
func monitorState(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	id, err := strconv.ParseInt(q.Args["monitor"], 10, 64)
	if err != nil || id <= 0 {
		return module.CheckAnswer{}, &module.Refused{Said: "Datadog knows a monitor by its number, and " + strconv.Quote(q.Args["monitor"]) + " is none."}
	}
	var m monitor
	err = asCompany(run, q.Question).get(ctx, fmt.Sprintf("/api/v1/monitor/%d", id), &m)
	switch {
	case gone(err):
		return module.CheckAnswer{}, &module.Refused{Said: fmt.Sprintf("Datadog has no monitor %d.", id)}
	case err != nil:
		return module.CheckAnswer{}, monitorList.unread(ctx, run, q.Question, err)
	}
	return module.CheckAnswer{Values: says(map[string]string{"state": m.state()})}, nil
}

// readsMonitors is whether the keys may read the monitors at all. That the KEYS are no
// longer good is no answer to it.
func readsMonitors(ctx context.Context, run *module.Run, q module.HoldsQuestion) (bool, error) {
	if _, err := proven(ctx, run, q.Question); err != nil {
		return false, err
	}
	err := asCompany(run, q.Question).get(ctx, monitorList.one, nil)
	if faultOf(err, module.OutcomeForbidden) != nil {
		return false, nil
	}
	return err == nil, err
}
