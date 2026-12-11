// Package eval holds the configuration profile generator's test cases and the checker that scores a generated profile
// against one.
package eval

import (
	"regexp"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
)

const (
	apple        = profilegenerator.PlatformApple
	windows      = profilegenerator.PlatformWindows
	android      = profilegenerator.PlatformAndroid
	mobileconfig = profilegenerator.ProfileTypeMobileconfig
	ddm          = profilegenerator.ProfileTypeDDM
	csp          = profilegenerator.ProfileTypeCSP
)

// RouteDecline is a Case.RoutesTo for a request the Apple router should decline.
const RouteDecline profilegenerator.ProfileType = "decline"

// Case is one request, as a Fleet server sends it, and what its generated profile must look like.
type Case struct {
	ID       string
	Platform profilegenerator.Platform
	// RoutesTo is the profile type the Apple router should pick for an Apple case, or RouteDecline.  It is empty when
	// the case expects a decline at generation, where either profile type is fine.
	RoutesTo profilegenerator.ProfileType
	// Canary cases are the quick check that the prompt still works at all.  The eval runner marks their failures, so a
	// broken prompt stands out from one case's flakiness.
	Canary       bool
	Instructions string
	Expect       Expect
	// ReadByEye is what a person has to check, because no substring assertion can.  The eval runner prints it with each
	// result.
	ReadByEye string
}

// Element is an XML element, matched with any attributes and surrounding whitespace.
type Element struct {
	Tag, Text string
}

// Expect is what a generated profile must look like.
//
// The substring lists are compared with all whitespace stripped from both sides, because the JSON formats have
// unpredictable indentation and an assertion like `"maximumTimeToLock": "300000"` would otherwise fail on formatting
// alone.  Assertions are substring-only by design.  Anything cleverer would be a validator, and the design decision for
// this generator was that there isn't one.  Properties that genuinely can't be checked this way (one dict per payload
// domain, distinct PayloadUUIDs, single-line CDATA) are noted on the case in ReadByEye.
type Expect struct {
	MustContain    []string
	MustNotContain []string
	// MustNotContainOutsideCDATA is MustNotContain with CDATA sections blanked first, for rules that are about the
	// profile rather than about a document the profile transports.  A CSP profile must not carry an XML declaration;
	// the WLANProfile inside its CDATA may.
	MustNotContainOutsideCDATA []string
	// Element matchers tolerate attributes, which a substring can't: '<Format>int</Format>' never matches the real
	// '<Format xmlns="syncml:metinf">int</Format>', and as a MustNotContain it would silently miss a wrong format.
	MustContainElement    []Element
	MustNotContainElement []Element
	// MustMatch is for values that are random per generation, where no fixed substring can stand in.  It is matched
	// against the whitespace-stripped profile.
	MustMatch []*regexp.Regexp
	// The delivery notes checks are case-insensitive, since notes are prose.
	DeliveryNotesMustContain    []string
	DeliveryNotesMustNotContain []string
	DeliveryNotesMustMatch      *regexp.Regexp
	// ReasonMustMatch is what the reason for an expected refusal must each match, for a refusal that has to tell the
	// admin something.
	ReasonMustMatch []*regexp.Regexp
	// ExpectFailure is for a request the generator should decline.  ReasonMustContain is checked against the reason it
	// gives, case-insensitively.
	ExpectFailure     bool
	ReasonMustContain []string
}

func Cases() []Case { return testCases }
