package eval

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

// Generated is a generated profile, as the checker sees it.
type Generated struct {
	Profile       string
	DeliveryNotes string
}

var (
	cdataSection        = regexp.MustCompile(`(?s)<!\[CDATA\[.*?\]\]>`)
	syncMLEnvelope      = regexp.MustCompile(`<SyncML|<SyncBody`)
	managementPlaneNode = regexp.MustCompile(`(?i)(?:/MSFT|\./SyncML)/(DMClient|DMAcc|EnrollmentStatusTracking)\b`)
	appLockerNode       = regexp.MustCompile(`(?i)/MSFT/AppLocker/`)
	execCommand         = regexp.MustCompile(`<Exec\b`)
	link                = regexp.MustCompile(`(?i)https?://|www\.`)
	randomSuffix        = regexp.MustCompile(`\.[0-9a-f]{8}$`)
)

// Check compares a generated profile against a case's expectations, and against the rules every profile of its type
// must follow.  It returns what failed, for a person to read.
func Check(expect Expect, generated Generated, profileType profilegenerator.ProfileType) []string {
	if expect.ExpectFailure {
		return []string{"expected this request to be refused, but a profile was generated"}
	}
	var failures []string
	profile := generated.Profile

	// MDMs treat a .mobileconfig without an XML declaration as signed, and reject it.
	if profileType == mobileconfig && !strings.HasPrefix(jstext.Trim(profile), "<?xml") {
		failures = append(failures, "does not start with an XML declaration")
	}
	if profileType == csp {
		outsideCDATA := withoutCDATA(profile)
		if strings.Contains(outsideCDATA, "<?xml") {
			failures = append(failures, "contains an XML declaration outside CDATA")
		}
		if syncMLEnvelope.MatchString(outsideCDATA) {
			failures = append(failures, "contains a SyncML envelope")
		}
		if node := managementPlaneNode.FindStringSubmatch(profile); node != nil {
			failures = append(failures, fmt.Sprintf("writes to the %s CSP, which the MDM uses to manage the device", node[1]))
		}
		if appLockerNode.MatchString(profile) {
			failures = append(failures, "writes to the AppLocker CSP, which the generator declines")
		}
		if execCommand.MatchString(outsideCDATA) {
			failures = append(failures, "contains an <Exec> command, which Fleet rejects")
		}
	}
	if profileType == ddm {
		failures = append(failures, checkDeclarationIdentifier(profile)...)
		if strings.Contains(profile, "AssetReference") {
			failures = append(failures, "references an asset declaration, which Fleet cannot deliver")
		}
	}

	deliveryNotes := strings.ToLower(generated.DeliveryNotes)
	for _, needle := range expect.DeliveryNotesMustContain {
		if !strings.Contains(deliveryNotes, strings.ToLower(needle)) {
			failures = append(failures, fmt.Sprintf("deliveryNotes missing expected text: %s -- deliveryNotes were %s", jsjson.Quote(needle), jsjson.Quote(generated.DeliveryNotes)))
		}
	}
	for _, needle := range expect.DeliveryNotesMustNotContain {
		if strings.Contains(deliveryNotes, strings.ToLower(needle)) {
			failures = append(failures, fmt.Sprintf("deliveryNotes contain forbidden text: %s -- deliveryNotes were %s", jsjson.Quote(needle), jsjson.Quote(generated.DeliveryNotes)))
		}
	}

	for _, element := range expect.MustContainElement {
		if !elementPattern(element.Tag, regexp.QuoteMeta(element.Text)).MatchString(profile) {
			// Name what was actually there.  Reporting only what was wanted makes a wrong value and an unmatched
			// pattern read identically, and the obvious conclusion is that the matcher is broken rather than the
			// profile.
			failure := fmt.Sprintf("missing expected element: <%s>%s</%s>", element.Tag, element.Text, element.Tag)
			var found []string
			for _, there := range elementPattern(element.Tag, `(?s:.*?)`).FindAllString(profile, -1) {
				if !slices.Contains(found, there) {
					found = append(found, there)
				}
			}
			found = found[:min(len(found), 3)]
			for i := range found {
				found[i] = jstext.CollapseSpaces(found[i])
			}
			if len(found) > 0 {
				failure += " -- found " + strings.Join(found, ", ")
			} else {
				failure += fmt.Sprintf(" -- no <%s> element in the profile at all", element.Tag)
			}
			failures = append(failures, failure)
		}
	}
	for _, element := range expect.MustNotContainElement {
		if elementPattern(element.Tag, regexp.QuoteMeta(element.Text)).MatchString(profile) {
			failures = append(failures, fmt.Sprintf("contains forbidden element: <%s>%s</%s>", element.Tag, element.Text, element.Tag))
		}
	}

	profileWithoutSpaces := jstext.WithoutSpaces(profile)
	for _, needle := range expect.MustContain {
		if !strings.Contains(profileWithoutSpaces, jstext.WithoutSpaces(needle)) {
			failures = append(failures, "missing expected substring: "+jsjson.Quote(needle))
		}
	}
	for _, needle := range expect.MustNotContain {
		if strings.Contains(profileWithoutSpaces, jstext.WithoutSpaces(needle)) {
			failures = append(failures, "contains forbidden substring: "+jsjson.Quote(needle))
		}
	}
	for _, pattern := range expect.MustMatch {
		if !pattern.MatchString(profileWithoutSpaces) {
			failures = append(failures, fmt.Sprintf("does not match pattern: %s", pattern))
		}
	}
	if len(expect.MustNotContainOutsideCDATA) > 0 {
		outsideCDATA := jstext.WithoutSpaces(withoutCDATA(profile))
		for _, needle := range expect.MustNotContainOutsideCDATA {
			if strings.Contains(outsideCDATA, jstext.WithoutSpaces(needle)) {
				failures = append(failures, "contains forbidden substring outside CDATA: "+jsjson.Quote(needle))
			}
		}
	}
	if expect.DeliveryNotesMustMatch != nil && !expect.DeliveryNotesMustMatch.MatchString(generated.DeliveryNotes) {
		failures = append(failures, fmt.Sprintf("delivery notes do not match %s -- they were %s", expect.DeliveryNotesMustMatch, jsjson.Quote(generated.DeliveryNotes)))
	}
	return failures
}

// CheckDeclineReason checks the reason given for a refusal the case expected.
func CheckDeclineReason(reason string, expect Expect) []string {
	var failures []string
	// The UI already links every refusal to the OS settings page, so a reason links nowhere else.
	if link.MatchString(reason) {
		failures = append(failures, "reason contains a link: "+jsjson.Quote(reason))
	}
	for _, needle := range expect.ReasonMustContain {
		if !strings.Contains(strings.ToLower(reason), strings.ToLower(needle)) {
			failures = append(failures, fmt.Sprintf("reason missing expected text: %s -- reason was %s", jsjson.Quote(needle), jsjson.Quote(reason)))
		}
	}
	for _, pattern := range expect.ReasonMustMatch {
		if !pattern.MatchString(reason) {
			failures = append(failures, fmt.Sprintf("reason does not match %s -- it was %s", pattern, jsjson.Quote(reason)))
		}
	}
	return failures
}

// checkDeclarationIdentifier checks a declaration's Identifier.  Apple's DeclarationBase caps it at 64 bytes, and the
// device rejects a longer one at delivery.
func checkDeclarationIdentifier(profile string) []string {
	declaration, err := jsjson.Parse([]byte(profile))
	identifier, ok := declaration.Get("Identifier")
	switch {
	case err != nil || !ok || identifier.Kind != jsjson.String || identifier.String == "":
		return []string{"has no Identifier"}
	case len(identifier.String) > 64:
		return []string{fmt.Sprintf("Identifier is %d bytes, over the 64 Apple allows: %s", len(identifier.String), jsjson.Quote(identifier.String))}
	}
	// The generator ends a replaced Identifier in a random segment, which doesn't make it any less a copy.
	if declarationType, ok := declaration.Get("Type"); ok && declarationType.Kind == jsjson.String && randomSuffix.ReplaceAllString(identifier.String, "") == declarationType.String {
		return []string{"Identifier is a copy of Type"}
	}
	return nil
}

// withoutCDATA blanks CDATA sections, replacing each with an empty one rather than deleting it, so a needle cannot be
// formed by splicing together the text on either side.
func withoutCDATA(profile string) string {
	return cdataSection.ReplaceAllString(profile, "<![CDATA[]]>")
}

func elementPattern(tag, text string) *regexp.Regexp {
	tag = regexp.QuoteMeta(tag)
	return regexp.MustCompile(`<` + tag + `(?:[` + jstext.Space + `][^>]*)?>[` + jstext.Space + `]*` + text + `[` + jstext.Space + `]*</` + tag + `>`)
}
