package profilegenerator

import (
	"context"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

// PolicyInterpretation is what failing an osquery policy risks, and what fixing it during maintenance does.
type PolicyInterpretation struct {
	Risks                                   string `json:"risks"`
	WhatWillProbablyHappenDuringMaintenance string `json:"whatWillProbablyHappenDuringMaintenance"`
}

// InterpretPolicy describes an osquery policy's risks and resolution from its SQL, with fleetdm.com's policy autofill
// prompt.  fleetdm.com answers a failed request with a message in both fields; here it is an error, an *llm.Error that
// says whether the model answered, so the caller decides what to show.
func (g *Generator) InterpretPolicy(ctx context.Context, sql string) (*PolicyInterpretation, error) {
	if sql == "" {
		return nil, ctxerr.New(ctx, "sql is required")
	}
	settings := g.models.PolicyAutofill
	resp, err := g.client.Prompt(ctx, llm.Request{
		Model:           settings.Model,
		Effort:          settings.Effort,
		DisableThinking: settings.DisableThinking,
		Prompt:          renderPrompt("policy-autofill.tmpl", map[string]string{"SQL": sql}),
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "interpreting an osquery policy")
	}
	answer, err := jsjson.Parse(resp.JSON)
	if err != nil || answer.Kind != jsjson.Object {
		return nil, ctxerr.Wrap(ctx, &llm.Error{Category: llm.CategoryUnreadable, ModelAnswered: true}, "reading the policy interpretation")
	}
	// The prompt asks for whatWillHappenDuringMaintenance, which gets a more decisive answer from the model than the
	// name Fleet's API uses.
	// A field the model left out or set to null is empty, as Fleet reads fleetdm.com's answer, and one that isn't text is
	// unusable.
	interpretation := &PolicyInterpretation{}
	for name, value := range map[string]*string{"risks": &interpretation.Risks, "whatWillHappenDuringMaintenance": &interpretation.WhatWillProbablyHappenDuringMaintenance} {
		text, ok := answer.Get(name)
		switch {
		case !ok, text.Kind == jsjson.Null:
		case text.Kind == jsjson.String:
			*value = text.String
		default:
			return nil, ctxerr.Wrap(ctx, &llm.Error{Category: llm.CategoryUnreadable, ModelAnswered: true}, "the policy interpretation was not usable")
		}
	}
	return interpretation, nil
}
