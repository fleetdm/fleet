// Command profile-generator generates a configuration profile, or a profile's name and description, for one request,
// and runs the generator's eval.
//
// Generating reads one JSON request on stdin and writes one JSON result on stdout:
//
//	{"kind": "profile" or "nameAndDescription", "platform": "apple", "windows", or "android", "instructions": "..."}
//
//	{"outcome": "generated", "result": {...}, "modelAnswered": true}
//	{"outcome": "couldNotGenerate", "reason": "...", "modelAnswered": true}
//	{"outcome": "refused", "modelAnswered": true}
//	{"outcome": "failed", "errorCategory": "rate_limited", "modelAnswered": false}
//	{"outcome": "invalidInput", "reason": "..."}
//
// A generated profile's result is {profileType, profile, profileFilename, deliveryNotes, items, additionalProfiles}, and
// a name and description's is {name, description}.  modelAnswered is false only when the generation itself got no answer
// from the model, so a caller that gives back requests the model never answered can tell which.  It exits 1 for failed and invalidInput,
// 2 for a command line it can't use, and 0 otherwise.  Logs go to stderr, never stdout.
//
// The API key comes from ANTHROPIC_API_KEY or OPENAI_API_KEY.  Without --low and --high, the tuned models are used,
// which are Anthropic's, so another provider needs both.  A request still running after --timeout fails with the
// error category "timeout".
//
// "profile-generator eval" generates every test case and reports each platform's pass rate and the router's accuracy.
// It exits 1 when any is below 95%.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/eval"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
)

// maxRequestBytes is far more than a request with 2000 characters of instructions takes.
const maxRequestBytes = 64 << 10

// The error categories the CLI adds to the llm package's.
const (
	categoryWrongProfileType llm.Category = "wrong_profile_type"
	categoryTimeout          llm.Category = "timeout"
	categoryInternal         llm.Category = "internal"
)

type newClientFunc func(llm.Provider, string) (llm.Client, error)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv, llm.New))
}

type request struct {
	Kind         string                    `json:"kind"`
	Platform     profilegenerator.Platform `json:"platform"`
	Instructions string                    `json:"instructions"`
}

type response struct {
	Outcome       string       `json:"outcome"`
	Result        any          `json:"result,omitempty"`
	Reason        string       `json:"reason,omitempty"`
	ErrorCategory llm.Category `json:"errorCategory,omitempty"`
	ModelAnswered *bool        `json:"modelAnswered,omitempty"`
}

// profileResult is a generated profile as Fleet reads it: its type first, since for a platform request it is the only
// place the caller learns what it got.
type profileResult struct {
	ProfileType profilegenerator.ProfileType `json:"profileType"`
	*profilegenerator.GeneratedProfile
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, newClient newClientFunc) int {
	isEval := len(args) > 0 && args[0] == "eval"
	if isEval {
		args = args[1:]
	}
	flags := flag.NewFlagSet("profile-generator", flag.ContinueOnError)
	flags.SetOutput(stderr)
	provider := flags.String("provider", string(llm.ProviderAnthropic), "the AI provider: anthropic or openai")
	low := flags.String("low", "", "the low model, for lookups, naming, and policy autofill (with --high, in place of the tuned models)")
	high := flags.String("high", "", "the high model, for the Apple router and every generation (with --low)")
	repeats := flags.Int("repeats", eval.DefaultRepeats, "eval: how many times each case runs")
	caseIDs := flags.String("case", "", "eval: a comma-separated list of the case IDs to run")
	platform := flags.String("platform", "", "eval: run only this platform's cases")
	routingOnly := flags.Bool("routing-only", false, "eval: only check where each Apple case is routed")
	logAll := flags.Bool("log-all", false, "eval: print every generated profile, passing ones included")
	timeout := flags.Duration("timeout", time.Minute, "how long a request is waited for")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	switch llm.Provider(*provider) {
	case llm.ProviderAnthropic, llm.ProviderOpenAI:
	default:
		fmt.Fprintf(stderr, "--provider must be anthropic or openai, not %q\n", *provider)
		return 2
	}
	if (*low == "") != (*high == "") {
		fmt.Fprintln(stderr, "--low and --high go together")
		return 2
	}
	if *low == "" && llm.Provider(*provider) != llm.ProviderAnthropic {
		fmt.Fprintf(stderr, "--provider %s needs --low and --high: the tuned models are Anthropic's\n", *provider)
		return 2
	}

	logger := slog.New(slog.NewTextHandler(stderr, nil))
	generator, err := newGenerator(llm.Provider(*provider), *low, *high, getenv, newClient, logger)
	if err != nil {
		fmt.Fprintln(stderr, err)
		if isEval {
			return 2
		}
		answered := false
		return write(stdout, stderr, response{Outcome: "failed", ErrorCategory: llm.CategoryInvalidKey, ModelAnswered: &answered})
	}

	if isEval {
		if *repeats < 1 || *repeats > eval.MaxRepeats {
			fmt.Fprintf(stderr, "--repeats must be from 1 to %d\n", eval.MaxRepeats)
			return 2
		}
		cases := slices.DeleteFunc(slices.Clone(eval.Cases()), func(c eval.Case) bool {
			return *caseIDs != "" && !slices.ContainsFunc(strings.Split(*caseIDs, ","), func(id string) bool { return strings.TrimSpace(id) == c.ID }) ||
				*routingOnly && (c.Platform != profilegenerator.PlatformApple || c.RoutesTo == "") ||
				*platform != "" && string(c.Platform) != *platform
		})
		if len(cases) == 0 {
			fmt.Fprintln(stderr, "no cases match --case, --platform, and --routing-only")
			return 2
		}
		summary := eval.Run(ctx, generator, cases, eval.Options{Repeats: *repeats, RoutingOnly: *routingOnly, LogAll: *logAll, Output: stdout})
		if !summary.Passes() {
			return 1
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	return write(stdout, stderr, respond(ctx, generator, stdin))
}

func newGenerator(provider llm.Provider, low, high string, getenv func(string) string, newClient newClientFunc, logger *slog.Logger) (*profilegenerator.Generator, error) {
	keyVariable := map[llm.Provider]string{llm.ProviderAnthropic: "ANTHROPIC_API_KEY", llm.ProviderOpenAI: "OPENAI_API_KEY"}[provider]
	key := getenv(keyVariable)
	if key == "" {
		return nil, fmt.Errorf("%s is not set", keyVariable)
	}
	client, err := newClient(provider, key)
	if err != nil {
		return nil, err
	}
	models := profilegenerator.FleetdmComModels
	if low != "" {
		models = profilegenerator.BYOModels(low, high)
	}
	return profilegenerator.New(client, models, logger), nil
}

// write writes the response, and is the exit code: 1 for a failure or invalid input, and 0 otherwise.
func write(stdout, stderr io.Writer, resp response) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(resp); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if resp.Outcome == "failed" || resp.Outcome == "invalidInput" {
		return 1
	}
	return 0
}

func respond(ctx context.Context, generator *profilegenerator.Generator, stdin io.Reader) response {
	body, err := readRequest(ctx, stdin)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return failure(err)
	case err != nil:
		return invalidInput("The request could not be read.")
	case len(body) > maxRequestBytes:
		return invalidInput(fmt.Sprintf("The request must be %d bytes or fewer.", maxRequestBytes))
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		return invalidInput("The request must be a JSON object.")
	}
	platforms := []profilegenerator.Platform{profilegenerator.PlatformApple, profilegenerator.PlatformWindows, profilegenerator.PlatformAndroid}
	if req.Kind == "nameAndDescription" {
		platforms = platforms[:2]
	}
	switch {
	case req.Kind != "profile" && req.Kind != "nameAndDescription":
		return invalidInput(`"kind" must be "profile" or "nameAndDescription".`)
	case !slices.Contains(platforms, req.Platform):
		return invalidInput(fmt.Sprintf(`"platform" must be one of %s for %s.`, strings.Trim(fmt.Sprint(platforms), "[]"), req.Kind))
	case strings.TrimSpace(req.Instructions) == "":
		return invalidInput(`"instructions" are required.`)
	}

	answered := true
	if req.Kind == "nameAndDescription" {
		named, err := generator.NameAndDescribe(ctx, req.Platform, req.Instructions)
		switch {
		case err != nil:
			return failure(err)
		case named.Declined:
			return response{Outcome: "refused", ModelAnswered: &answered}
		}
		return response{Outcome: "generated", Result: named, ModelAnswered: &answered}
	}

	result, err := generator.Generate(ctx, req.Platform, req.Instructions)
	switch {
	case err != nil:
		return failure(err)
	case result.ContentDidNotMatchProfileType:
		// A generation that went wrong rather than a decline.
		return response{Outcome: "failed", ErrorCategory: categoryWrongProfileType, ModelAnswered: &answered}
	case result.Refused:
		return response{Outcome: "refused", ModelAnswered: &answered}
	case result.Profile == nil:
		return response{Outcome: "couldNotGenerate", Reason: result.Reason, ModelAnswered: &answered}
	}
	return response{Outcome: "generated", Result: profileResult{ProfileType: result.ProfileType, GeneratedProfile: result.Profile}, ModelAnswered: &answered}
}

// readRequest reads the request, up to one byte past the limit, and gives up at the deadline: a caller that never closes
// stdin would otherwise hold the read open forever.  The read itself can't be interrupted, but the process exits soon
// after.
func readRequest(ctx context.Context, stdin io.Reader) ([]byte, error) {
	type read struct {
		body []byte
		err  error
	}
	done := make(chan read, 1)
	go func() {
		body, err := io.ReadAll(io.LimitReader(stdin, maxRequestBytes+1))
		done <- read{body, err}
	}()
	select {
	case r := <-done:
		return r.body, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func invalidInput(reason string) response {
	return response{Outcome: "invalidInput", Reason: reason}
}

// failure is a failed request.  It's reported as unanswered only when the generation itself got no answer: a timeout is
// unanswered even when a lookup or the router answered before it.  An answer that couldn't be used is answered: it
// still cost a generation, and a bug may have come after one.
func failure(err error) response {
	if errors.Is(err, context.DeadlineExceeded) {
		answered := false
		return response{Outcome: "failed", ErrorCategory: categoryTimeout, ModelAnswered: &answered}
	}
	if errors.Is(err, profilegenerator.ErrInstructionsTooLong) {
		return invalidInput(fmt.Sprintf("Instructions must be %d characters or fewer.", profilegenerator.MaxInstructionsLength))
	}
	resp := response{Outcome: "failed", ErrorCategory: categoryInternal}
	answered := true
	if llmErr, ok := errors.AsType[*llm.Error](err); ok {
		resp.ErrorCategory, answered = llmErr.Category, llmErr.ModelAnswered
	}
	if errors.Is(err, profilegenerator.ErrNamingTimedOut) {
		resp.ErrorCategory = categoryTimeout
	}
	resp.ModelAnswered = &answered
	return resp
}
