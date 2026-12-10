package eval

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
)

const (
	// DefaultRepeats is how many times each case runs.  The generator isn't deterministic, so one green run says less
	// than it looks like it does: a case that fails one run in three is a case that fails.
	DefaultRepeats = 3
	// MaxRepeats keeps a mistyped repeat count from costing hundreds of real model calls.
	MaxRepeats = 10
	// maxElapsed is how long Fleet waits.  A profile the admin waits half a minute for is a broken feature even when
	// it's right, so latency is checked like content, declines included.
	maxElapsed = 10 * time.Second
	// passRate is the share of generations each profile type, and the router, must get right.  A run is judged on its
	// success rate rather than on one generation out of hundreds coming back wrong.
	passRate = 0.95
	// appleDeclines tallies the Apple requests that should be declined, by the router or at generation, which have no
	// profile type to tally under.
	appleDeclines = "apple declines"
)

var (
	// retryPause is how long a generation the API rate-limited or couldn't serve waits before its one retry, so the
	// API's trouble doesn't count against a case.
	retryPause = 3 * time.Second
	// attemptTimeout is how long one generation is waited for, well past the latency budget so a slow one is reported
	// as slow, while a stalled one doesn't hold up the cases after it.
	attemptTimeout = 60 * time.Second
)

// Options is how an eval runs.
type Options struct {
	// Repeats is how many times each case runs, from 1 to MaxRepeats.
	Repeats int
	// RoutingOnly asks only where each Apple case with a route is routed, which makes the router's call alone, for
	// working on the router.
	RoutingOnly bool
	// LogAll prints every generated profile, passing ones included, so what no assertion covers can be read.
	LogAll bool
	// Output is where the results and the summary are written.
	Output io.Writer
}

// Summary is an eval's tally.
type Summary struct {
	// ProfileTypes is the tally for each profile type the cases expect, in the order the cases first name them.
	ProfileTypes []Tally
	Routing      RoutingTally
	// Errors is runs that failed without a generation to tally, such as a router call that errored.
	Errors int
}

// Tally is how many of one profile type's generations passed.  An Apple case is tallied under the profile type it
// should be routed to, so one profile type's passes can't hide the other's failures.
type Tally struct {
	ProfileType string
	Ran         int
	Passed      int
}

// RoutingTally is how many Apple requests were routed where their cases say, and where the others went.
type RoutingTally struct {
	Ran     int
	Correct int
	// Wrong counts each "expected -> actual" route.
	Wrong map[string]int
}

// Passes is whether every profile type and the router meet the pass rate, nothing else failed, and something ran.
func (s Summary) Passes() bool {
	if len(s.ProfileTypes) == 0 && s.Routing.Ran == 0 {
		return false
	}
	for _, tally := range s.ProfileTypes {
		if float64(tally.Passed) < passRate*float64(tally.Ran) {
			return false
		}
	}
	return s.Errors == 0 && float64(s.Routing.Correct) >= passRate*float64(s.Routing.Ran)
}

// outcome is one run of a case.
type outcome struct {
	result  *profilegenerator.Result
	route   *profilegenerator.AppleRoute
	err     error
	elapsed time.Duration
}

// Run runs each case opts.Repeats times and writes each result and a summary to opts.Output.  Cases run one after
// another, and a case's repeats together, so a run measures the prompt rather than the API's rate limit.
func Run(ctx context.Context, generator *profilegenerator.Generator, cases []Case, opts Options) Summary {
	summary := Summary{Routing: RoutingTally{Wrong: map[string]int{}}}
	tallies := map[string]Tally{}
	var profileTypes []string
	for _, c := range cases {
		if opts.RoutingOnly && (c.Platform != profilegenerator.PlatformApple || c.RoutesTo == "") {
			continue
		}
		outcomes := make([]outcome, opts.Repeats)
		var wg sync.WaitGroup
		for i := range outcomes {
			wg.Go(func() { outcomes[i] = runOnce(ctx, generator, c, opts.RoutingOnly) })
		}
		wg.Wait()

		for i, out := range outcomes {
			failures, routedTo := assess(c, out, opts.RoutingOnly)
			// A route is tallied apart from the platforms, since a request routed the wrong way already fails as a
			// generation.
			if c.RoutesTo != "" && out.err == nil {
				summary.Routing.Ran++
				if routedTo == c.RoutesTo {
					summary.Routing.Correct++
				} else {
					summary.Routing.Wrong[fmt.Sprintf("%s -> %s", c.RoutesTo, routedTo)]++
				}
			}
			switch {
			case opts.RoutingOnly && out.err != nil:
				summary.Errors++
			case !opts.RoutingOnly:
				profileType := expectedProfileType(c)
				tally, ok := tallies[profileType]
				if !ok {
					tally.ProfileType = profileType
					profileTypes = append(profileTypes, profileType)
				}
				tally.Ran++
				if len(failures) == 0 {
					tally.Passed++
				}
				tallies[profileType] = tally
			}
			writeResult(opts, c, i, out, failures)
		}
	}
	for _, profileType := range profileTypes {
		summary.ProfileTypes = append(summary.ProfileTypes, tallies[profileType])
	}
	writeSummary(opts.Output, summary)
	return summary
}

// expectedProfileType is the profile type a case's generation is tallied under.
func expectedProfileType(c Case) string {
	switch {
	case c.Platform == profilegenerator.PlatformWindows:
		return string(profilegenerator.ProfileTypeCSP)
	case c.Platform == profilegenerator.PlatformAndroid:
		return string(profilegenerator.ProfileTypeAndroid)
	case c.RoutesTo == mobileconfig || c.RoutesTo == ddm:
		return string(c.RoutesTo)
	}
	return appleDeclines
}

// runOnce generates a case once, or routes it, and times it.  A generation the API rate-limited or couldn't serve is
// retried once after a pause, and timed from the retry.
func runOnce(ctx context.Context, generator *profilegenerator.Generator, c Case, routingOnly bool) outcome {
	for attempt := 1; ; attempt++ {
		startedAt := time.Now()
		attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		var out outcome
		if routingOnly {
			out.route, out.err = generator.RouteApple(attemptCtx, c.Instructions)
		} else {
			out.result, out.err = generator.Generate(attemptCtx, c.Platform, c.Instructions)
		}
		out.elapsed = time.Since(startedAt)
		if out.err != nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			out.err = fmt.Errorf("gave up after %s: %w", attemptTimeout, out.err)
		}
		cancel()
		if attempt == 1 && isWorthRetryingAfterAPause(out.err) {
			select {
			case <-time.After(retryPause):
				continue
			case <-ctx.Done():
			}
		}
		return out
	}
}

func isWorthRetryingAfterAPause(err error) bool {
	llmErr, ok := errors.AsType[*llm.Error](err)
	return ok && (llmErr.StatusCode == 429 || llmErr.StatusCode >= 500)
}

// assess is what went wrong with one run of a case, and where an Apple request was routed: a profile type,
// RouteDecline, or empty when it wasn't routed.
func assess(c Case, out outcome, routingOnly bool) (failures []string, routedTo profilegenerator.ProfileType) {
	if out.err != nil {
		return []string{"unexpected error: " + out.err.Error()}, ""
	}
	route := out.route
	if out.result != nil {
		route = out.result.Route
	}
	if route != nil {
		routedTo = route.ProfileType
		if route.Declined {
			routedTo = RouteDecline
		}
		if c.RoutesTo != "" && routedTo != c.RoutesTo {
			failures = append(failures, fmt.Sprintf("routed to %s rather than %s", routedTo, c.RoutesTo))
		}
	}
	if routingOnly {
		return failures, routedTo
	}

	result := out.result
	switch {
	case c.Expect.ExpectFailure && result.ContentDidNotMatchProfileType:
		failures = append(failures, fmt.Sprintf("expected this request to be refused, but it generated content that isn't a %s profile", result.ProfileType))
	case c.Expect.ExpectFailure && result.Profile != nil:
		failures = append(failures, "expected this request to be refused, but a profile was generated")
	case c.Expect.ExpectFailure:
		failures = append(failures, CheckDeclineReason(result.Reason, c.Expect)...)
	case result.ContentDidNotMatchProfileType:
		failures = append(failures, fmt.Sprintf("generated content that isn't a %s profile", result.ProfileType))
	case result.Profile == nil:
		failures = append(failures, "declined but a profile was expected -- reason given: "+cmp.Or(result.Reason, "(none)"))
	default:
		failures = append(failures, Check(c.Expect, Generated{Profile: result.Profile.Profile, DeliveryNotes: result.Profile.DeliveryNotes}, result.ProfileType)...)
	}
	// Checked after the content, so a case that is both wrong and slow reports the wrong part first.
	if out.elapsed > maxElapsed {
		failures = append(failures, fmt.Sprintf("took %s%s, over the %s budget", out.elapsed.Round(time.Millisecond), timings(result), maxElapsed))
	}
	return failures, routedTo
}

func timings(result *profilegenerator.Result) string {
	t := result.Timings
	return fmt.Sprintf(" (routing %s, lookups %s, generation %s)", t.Routing.Round(time.Millisecond), t.Configuration.Round(time.Millisecond), t.Generation.Round(time.Millisecond))
}

var admxTemplateInCDATA = regexp.MustCompile(`<!\[CDATA\[(\s*(?:<\?xml[^>]*\?>\s*)?<policyDefinitions[\s\S]*?)\]\]>`)

// withADMXTemplatesCollapsed is a profile with the ADMX templates it installs, each hundreds of KB, shown by size.
func withADMXTemplatesCollapsed(profile string) string {
	return admxTemplateInCDATA.ReplaceAllStringFunc(profile, func(match string) string {
		return fmt.Sprintf("<![CDATA[…ADMX template, %d KB…]]>", (len(match)+512)/1024)
	})
}

func writeResult(opts Options, c Case, repeat int, out outcome, failures []string) {
	verdict := "PASS"
	if len(failures) > 0 {
		verdict = "FAIL"
	}
	canary := ""
	if c.Canary {
		canary = " (CANARY)"
	}
	fmt.Fprintf(opts.Output, "%s %-8s %s #%d%s  %s\n", verdict, c.Platform, c.ID, repeat+1, canary, out.elapsed.Round(100*time.Millisecond))
	if len(failures) == 0 && !opts.LogAll {
		return
	}
	var details strings.Builder
	for _, failure := range failures {
		details.WriteString("  - " + failure + "\n")
	}
	if c.ReadByEye != "" {
		details.WriteString("  Read by eye: " + c.ReadByEye + "\n")
	}
	route := out.route
	if out.result != nil {
		route = out.result.Route
	}
	if route != nil {
		details.WriteString(describeRoute(route))
	}
	if result := out.result; result != nil {
		switch {
		case result.ProfileType == profilegenerator.ProfileTypeCSP:
			details.WriteString("  CSP areas provided: " + listOr(result.WindowsCSPAreasProvided, "(none -- generated without the node reference)") + "\n")
		case result.ProfileType == profilegenerator.ProfileTypeMobileconfig:
			details.WriteString("  Payload types provided: " + listOr(result.ApplePayloadTypesProvided, "(none -- generated from the full schema)") + "\n")
		}
		if result.Profile != nil {
			fmt.Fprintf(&details, "  profileFilename: %s\n  deliveryNotes: %q\n\n%s\n\n  settingsEnforced: %v\n", result.Profile.ProfileFilename, result.Profile.DeliveryNotes, withADMXTemplatesCollapsed(result.Profile.Profile), result.Profile.Items)
		} else if result.Reason != "" {
			details.WriteString("  Reason: " + result.Reason + "\n")
		}
	}
	fmt.Fprintln(opts.Output, details.String())
}

func describeRoute(route *profilegenerator.AppleRoute) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  Routed because: %s (router took %s)\n", cmp.Or(route.DecidedBecause, "(no reason recorded)"), route.Duration.Round(time.Millisecond))
	if route.Reason != "" {
		b.WriteString("  Decline reason: " + route.Reason + "\n")
	}
	b.WriteString("  Platforms named: " + listOr(route.PlatformsNamed, "(none)") + "\n")
	for _, setting := range route.Settings {
		path := func(key *profilegenerator.RoutedKey) string {
			if key == nil {
				return "none"
			}
			return key.TypeName + "/" + key.KeyPath
		}
		fmt.Fprintf(&b, "    %q: declaration %s, .mobileconfig %s\n", setting.Setting, path(setting.Declaration), path(setting.Payload))
	}
	return b.String()
}

func listOr(values []string, empty string) string {
	if len(values) == 0 {
		return empty
	}
	return strings.Join(values, ", ")
}

func writeSummary(w io.Writer, summary Summary) {
	percent := func(passed, ran int) string {
		if ran == 0 {
			return "n/a"
		}
		return fmt.Sprintf("%.1f%%", 100*float64(passed)/float64(ran))
	}
	fmt.Fprintln(w, "\n==== Profile generator summary ====")
	var below []string
	for _, tally := range summary.ProfileTypes {
		fmt.Fprintf(w, "  %-14s %4d ran  %4d passed  %6s\n", tally.ProfileType, tally.Ran, tally.Passed, percent(tally.Passed, tally.Ran))
		if float64(tally.Passed) < passRate*float64(tally.Ran) {
			below = append(below, tally.ProfileType)
		}
	}
	if summary.Routing.Ran > 0 {
		fmt.Fprintf(w, "  %-14s %4d ran  %4d correct %6s\n", "routing", summary.Routing.Ran, summary.Routing.Correct, percent(summary.Routing.Correct, summary.Routing.Ran))
		for _, route := range slices.Sorted(maps.Keys(summary.Routing.Wrong)) {
			fmt.Fprintf(w, "    expected %s: %d\n", route, summary.Routing.Wrong[route])
		}
		if float64(summary.Routing.Correct) < passRate*float64(summary.Routing.Ran) {
			below = append(below, "routing")
		}
	}
	switch {
	case len(summary.ProfileTypes) == 0 && summary.Routing.Ran == 0:
		fmt.Fprintln(w, "\nNothing ran.")
	case len(below) > 0:
		fmt.Fprintf(w, "\nBelow the %.0f%% threshold: %s.\n", 100*passRate, strings.Join(below, ", "))
	default:
		fmt.Fprintf(w, "\nEverything meets the %.0f%% threshold.\n", 100*passRate)
	}
	if summary.Errors > 0 {
		fmt.Fprintf(w, "%d run(s) failed without a generation.\n", summary.Errors)
	}
}
