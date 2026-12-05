// Package eval holds the configuration profile generator's test cases and the checker that scores a generated profile
// against one.
package eval

import (
	"fmt"
	"regexp"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
)

// Every case runs the way a Fleet server asks, with Fleet's own rules on.  The website's cases also run the way its
// public page asks, which isn't ported.
const (
	mobileconfig = profilegenerator.ProfileTypeMobileconfig
	ddm          = profilegenerator.ProfileTypeDDM
	csp          = profilegenerator.ProfileTypeCSP
	android      = profilegenerator.ProfileTypeAndroid
)

// RouteDecline is a FleetRequest.RoutesTo for a request the Apple router should decline.
const RouteDecline profilegenerator.ProfileType = "decline"

// Case is one request and what its generated profile must look like.
type Case struct {
	ID          string
	ProfileType profilegenerator.ProfileType
	// Canary cases are the quick check that the prompt still works at all.
	Canary       bool
	Instructions string
	Expect       Expect
	// ReadByEye is what a person has to check, because no substring assertion can.
	ReadByEye string
	// Fleet is how an Apple case runs when it doesn't route to its own profile type with its own expectations.
	Fleet *FleetRequest
}

// FleetRequest overrides how an Apple case runs as a Fleet request, which sends a platform rather than a profile type.
type FleetRequest struct {
	// RoutesTo is the profile type the Apple router should pick, or RouteDecline.
	RoutesTo profilegenerator.ProfileType
	// Expect must be set when RoutesTo is another profile type.
	Expect *Expect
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
	// ExpectFailure is for a request the generator should decline.
	ExpectFailure bool
}

// Cases is every test case.
func Cases() []Case { return testCases }

// FleetExpectations is what a case's request must produce, and for an Apple case, the profile type the Apple router
// should pick.  The route is empty when there is nothing to check: the case isn't Apple, or it expects a decline anyway.
func (c Case) FleetExpectations() (routesTo profilegenerator.ProfileType, expect Expect) {
	if c.ProfileType != mobileconfig && c.ProfileType != ddm {
		return "", c.Expect
	}
	if !c.Expect.ExpectFailure {
		routesTo = c.ProfileType
	}
	expect = c.Expect
	if c.Fleet != nil {
		if c.Fleet.RoutesTo != "" {
			routesTo = c.Fleet.RoutesTo
		}
		switch {
		case c.Fleet.Expect != nil:
			expect = *c.Fleet.Expect
		case routesTo == RouteDecline:
			expect = Expect{ExpectFailure: true}
		}
	}
	return routesTo, expect
}

// validate is the check the website runs when its cases load.
func (c Case) validate() error {
	if c.Fleet != nil && c.Fleet.RoutesTo != "" && c.Fleet.RoutesTo != c.ProfileType && c.Fleet.RoutesTo != RouteDecline && c.Fleet.Expect == nil {
		return fmt.Errorf("the case %s routes to %s as a Fleet request, so it needs a Fleet.Expect for that format", c.ID, c.Fleet.RoutesTo)
	}
	return nil
}
