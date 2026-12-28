package profilegenerator

import (
	"context"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

const (
	// Fleet's limits on a profile's name and description.
	maxNameLength        = 255
	maxDescriptionLength = 1023
)

// namingTimeout is how long NameAndDescribe waits for the model.  Fleet waits 10 seconds, so a slower answer is given
// up on and reported as a failure rather than arriving after Fleet has stopped waiting.  A var so tests don't wait 8
// seconds.
var namingTimeout = 8 * time.Second

// namingSystemPrompts is the naming prompt for each platform a profile can be named for.  An Apple profile becomes a
// declaration or a .mobileconfig only once it is generated, at the same time as this, so its description says what it
// does rather than naming a key that could contradict the profile.  A Windows profile is always CSP, so it can name
// nodes.
var namingSystemPrompts = map[Platform]string{
	PlatformApple:   renderPrompt("naming-system-apple.tmpl", nil),
	PlatformWindows: renderPrompt("naming-system-windows.tmpl", nil),
}

// ErrNamingTimedOut is a name and description that took longer than namingTimeout.
var ErrNamingTimedOut = errors.New("naming and describing a configuration profile took too long")

// NameAndDescription is a generated profile's name and description, or Declined when the model refused to name one.
type NameAndDescription struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Declined    bool   `json:"-"`
}

// NameAndDescribe names and describes the profile an IT admin's instructions ask for, quickly enough to show while the
// profile itself is generated.  An error is instructions that are empty or too long, checked before the model is asked,
// a failed request to the model, a timeout, or an answer that can't be used; an *llm.Error says whether the model
// answered.
func (g *Generator) NameAndDescribe(ctx context.Context, platform Platform, instructions string) (*NameAndDescription, error) {
	if err := checkInstructions(ctx, instructions); err != nil {
		return nil, err
	}
	system, ok := namingSystemPrompts[platform]
	if !ok {
		return nil, ctxerr.Errorf(ctx, "unsupported platform %q", platform)
	}
	ctx, cancel := context.WithTimeout(ctx, g.deadline(namingTimeout))
	defer cancel()
	settings := g.models.NameAndDescription
	resp, err := g.client.Prompt(ctx, llm.Request{
		Model:           settings.Model,
		Effort:          settings.Effort,
		DisableThinking: settings.DisableThinking,
		SystemPrompt:    system,
		Prompt:          renderPrompt("naming-prompt.tmpl", map[string]string{"Instructions": instructions}),
	})
	if llmErr, ok := errors.AsType[*llm.Error](err); ok && llmErr.Category == llm.CategoryRefused {
		// A refusal is a decline, reported the way a profile that couldn't be generated is, rather than a failure.
		return &NameAndDescription{Declined: true}, nil
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ctxerr.Wrap(ctx, errors.Join(ErrNamingTimedOut, err), "naming and describing a configuration profile")
		}
		return nil, ctxerr.Wrap(ctx, err, "naming and describing a configuration profile")
	}
	answer, err := jsjson.Parse(resp.JSON)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, &llm.Error{Category: llm.CategoryUnreadable, ModelAnswered: true}, "reading the name and description")
	}
	name, description := field(answer, "name"), field(answer, "description")
	if name.Kind != jsjson.String || description.Kind != jsjson.String || jstext.Trim(name.String) == "" || jstext.Trim(description.String) == "" {
		return nil, ctxerr.Wrap(ctx, &llm.Error{Category: llm.CategoryUnreadable, ModelAnswered: true}, "the model's name and description were not usable")
	}
	// Cut to Fleet's limits as a backstop, counted in code points like the instructions are.
	return &NameAndDescription{
		Name:        firstCodePoints(jstext.Trim(name.String), maxNameLength),
		Description: firstCodePoints(jstext.Trim(description.String), maxDescriptionLength),
	}, nil
}

func firstCodePoints(s string, n int) string {
	for i := 0; i < len(s); i += jsjson.CodePointWidth(s[i:]) {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// MaxInstructionsLength is the most code points an IT admin's instructions can be.
const MaxInstructionsLength = 2000

// ErrInstructionsTooLong is instructions longer than MaxInstructionsLength.
var ErrInstructionsTooLong = errors.New("instructions must be 2000 characters or fewer")

func checkInstructions(ctx context.Context, instructions string) error {
	if instructions == "" {
		return ctxerr.New(ctx, "instructions are required")
	}
	if utf8.RuneCountInString(instructions) > MaxInstructionsLength {
		return ctxerr.Wrap(ctx, ErrInstructionsTooLong, "checking the instructions")
	}
	return nil
}
