package eval

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

const (
	// DefaultRepeats is how many times each case runs.  The generator isn't deterministic, so one green run says less
	// than it looks like it does: a case that fails one run in three is a case that fails.
	DefaultRepeats = 3
	// MaxRepeats keeps a mistyped repeat count from costing hundreds of real model calls.
	MaxRepeats = 10
	// DefaultLatencyBudget is how long Fleet waits for fleetdm.com.  A profile the admin waits half a minute for is a
	// broken feature even when it's right, so latency is checked like content, declines included.
	DefaultLatencyBudget = 10 * time.Second
	// BYOLatencyBudget is how long Fleet waits for a customer's own models.  It covers the whole request, which Fleet
	// sends to the provider itself.
	BYOLatencyBudget = 9500 * time.Millisecond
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
	// attemptTimeout is how long one generation is waited for, or twice the latency budget when that's longer: well past
	// the budget so a slow one is reported as slow, while a stalled one doesn't hold up the cases after it.
	attemptTimeout = 60 * time.Second
)

// Options is how an eval runs.
type Options struct {
	// Repeats is how many times each case runs, from 1 to MaxRepeats.
	Repeats int
	// RoutingOnly asks only where each Apple case with a route is routed, which makes the router's call alone, for
	// working on the router.
	RoutingOnly bool
	// Naming names and describes each Apple and Windows case rather than generating it.
	Naming bool
	// LogAll prints every generated profile, passing ones included, so what no assertion covers can be read.
	LogAll bool
	// LatencyBudget is how long a generation may take, DefaultLatencyBudget when zero.  Naming has its own deadline.
	LatencyBudget time.Duration
	// Usage, when set, is the generator's client, and its tally is added to the summary.
	Usage *UsageCounter
	// Label says what was evaluated, such as the provider and models, at the top of the summary.
	Label string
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
	// Latencies is how long each run that didn't error took, by what it was tallied under: a profile type, a naming
	// platform, or "routing" for a routing-only run.
	Latencies map[string][]time.Duration
	// OverBudget is how many runs failed for taking longer than the latency budget, whatever else was wrong.
	OverBudget int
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
	named   *profilegenerator.NameAndDescription
	err     error
	elapsed time.Duration
}

const routingTally = "routing"

// Run runs each case opts.Repeats times and writes each result and a summary to opts.Output.  Cases run one after
// another, and a case's repeats together, so a run measures the prompt rather than the API's rate limit.
func Run(ctx context.Context, generator *profilegenerator.Generator, cases []Case, opts Options) Summary {
	opts.LatencyBudget = cmp.Or(opts.LatencyBudget, DefaultLatencyBudget)
	summary := Summary{Routing: RoutingTally{Wrong: map[string]int{}}, Latencies: map[string][]time.Duration{}}
	tallies := map[string]Tally{}
	var profileTypes []string
	tally := func(name string, passed bool) {
		t, ok := tallies[name]
		if !ok {
			t.ProfileType = name
			profileTypes = append(profileTypes, name)
		}
		t.Ran++
		if passed {
			t.Passed++
		}
		tallies[name] = t
	}
	for _, c := range cases {
		if opts.RoutingOnly && (c.Platform != profilegenerator.PlatformApple || c.RoutesTo == "") ||
			opts.Naming && !CanBeNamed(c) {
			continue
		}
		outcomes := make([]outcome, opts.Repeats)
		var wg sync.WaitGroup
		for i := range outcomes {
			wg.Go(func() { outcomes[i] = runOnce(ctx, generator, c, opts) })
		}
		wg.Wait()

		for i, out := range outcomes {
			if opts.Naming {
				failures := assessNaming(c, out)
				name := "naming " + string(c.Platform)
				tally(name, len(failures) == 0)
				if out.err == nil {
					summary.Latencies[name] = append(summary.Latencies[name], out.elapsed)
				}
				writeResult(opts, c, i, out, failures)
				continue
			}
			failures, routedTo := assess(c, out, opts.RoutingOnly, opts.LatencyBudget)
			if out.err == nil && !opts.RoutingOnly && out.elapsed > opts.LatencyBudget {
				summary.OverBudget++
			}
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
			case opts.RoutingOnly:
				summary.Latencies[routingTally] = append(summary.Latencies[routingTally], out.elapsed)
			default:
				profileType := expectedProfileType(c)
				tally(profileType, len(failures) == 0)
				if out.err == nil {
					summary.Latencies[profileType] = append(summary.Latencies[profileType], out.elapsed)
				}
			}
			writeResult(opts, c, i, out, failures)
		}
	}
	for _, profileType := range profileTypes {
		summary.ProfileTypes = append(summary.ProfileTypes, tallies[profileType])
	}
	writeSummary(opts, summary)
	return summary
}

// CanBeNamed is whether a case's platform is one a profile can be named and described for.
func CanBeNamed(c Case) bool {
	return c.Platform == profilegenerator.PlatformApple || c.Platform == profilegenerator.PlatformWindows
}

// assessNaming is what went wrong with one naming run.  NameAndDescribe gives up at its own deadline, so a slow answer
// is an error.  A request the generator should decline may be named or declined, since its profile is declined either
// way.
func assessNaming(c Case, out outcome) []string {
	switch {
	case out.err != nil:
		return []string{"unexpected error: " + out.err.Error()}
	case out.named.Declined && !c.Expect.ExpectFailure:
		return []string{"declined to name a profile the case expects"}
	}
	return nil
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

// runOnce generates, routes, or names a case once, and times it.  A generation the API rate-limited or couldn't serve is
// retried once after a pause, and timed from the retry.
func runOnce(ctx context.Context, generator *profilegenerator.Generator, c Case, opts Options) outcome {
	for attempt := 1; ; attempt++ {
		startedAt := time.Now()
		timeout := max(attemptTimeout, 2*opts.LatencyBudget)
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		var out outcome
		switch {
		case opts.RoutingOnly:
			out.route, out.err = generator.RouteApple(attemptCtx, c.Instructions)
		case opts.Naming:
			out.named, out.err = generator.NameAndDescribe(attemptCtx, c.Platform, c.Instructions)
		default:
			out.result, out.err = generator.Generate(attemptCtx, c.Platform, c.Instructions)
		}
		out.elapsed = time.Since(startedAt)
		if out.err != nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			out.err = ctxerr.Wrapf(ctx, out.err, "gave up after %s", timeout)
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
func assess(c Case, out outcome, routingOnly bool, latencyBudget time.Duration) (failures []string, routedTo profilegenerator.ProfileType) {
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
	if out.elapsed > latencyBudget {
		failures = append(failures, fmt.Sprintf("took %s%s, over the %s budget", out.elapsed.Round(time.Millisecond), timings(result), latencyBudget))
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
	if named := out.named; named != nil {
		fmt.Fprintf(&details, "  Name: %s\n  Description: %s\n", named.Name, named.Description)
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

func writeSummary(opts Options, summary Summary) {
	w := opts.Output
	percent := func(passed, ran int) string {
		if ran == 0 {
			return "n/a"
		}
		return fmt.Sprintf("%.1f%%", 100*float64(passed)/float64(ran))
	}
	latency := func(name string) string {
		durations := summary.Latencies[name]
		if len(durations) == 0 {
			return ""
		}
		return fmt.Sprintf("  p50 %6s  p95 %6s", roundForSummary(percentile(durations, 0.5)), roundForSummary(percentile(durations, 0.95)))
	}
	fmt.Fprintln(w, "\n==== Profile generator summary ====")
	if opts.Label != "" {
		fmt.Fprintln(w, "  "+opts.Label)
	}
	var below []string
	for _, tally := range summary.ProfileTypes {
		fmt.Fprintf(w, "  %-14s %4d ran  %4d passed  %6s%s\n", tally.ProfileType, tally.Ran, tally.Passed, percent(tally.Passed, tally.Ran), latency(tally.ProfileType))
		if float64(tally.Passed) < passRate*float64(tally.Ran) {
			below = append(below, tally.ProfileType)
		}
	}
	if summary.Routing.Ran > 0 {
		fmt.Fprintf(w, "  %-14s %4d ran  %4d correct %6s%s\n", "routing", summary.Routing.Ran, summary.Routing.Correct, percent(summary.Routing.Correct, summary.Routing.Ran), latency(routingTally))
		for _, route := range slices.Sorted(maps.Keys(summary.Routing.Wrong)) {
			fmt.Fprintf(w, "    expected %s: %d\n", route, summary.Routing.Wrong[route])
		}
		if float64(summary.Routing.Correct) < passRate*float64(summary.Routing.Ran) {
			below = append(below, "routing")
		}
	}
	if all := slices.Concat(slices.Collect(maps.Values(summary.Latencies))...); len(all) > 0 {
		fmt.Fprintf(w, "\n  Latency of the %d runs without an error: p50 %s, p95 %s, max %s", len(all), roundForSummary(percentile(all, 0.5)), roundForSummary(percentile(all, 0.95)), roundForSummary(slices.Max(all)))
		if !opts.Naming && !opts.RoutingOnly {
			fmt.Fprintf(w, "; %d over the %s budget", summary.OverBudget, opts.LatencyBudget)
		}
		fmt.Fprintln(w, ".")
	}
	if opts.Usage != nil {
		opts.Usage.write(w)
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

// percentile is the nearest-rank percentile, p from 0 to 1, of one or more durations.
func percentile(durations []time.Duration, p float64) time.Duration {
	sorted := slices.Sorted(slices.Values(durations))
	rank := int(math.Ceil(p * float64(len(sorted))))
	return sorted[max(rank, 1)-1]
}

func roundForSummary(d time.Duration) time.Duration {
	return d.Round(100 * time.Millisecond)
}
