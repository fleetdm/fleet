package profilegenerator

import (
	"fmt"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

var (
	firstDataElement    = jstext.MustCompileRegexp(`(<Data\b[^>]*>)([\s\S]*?)(</Data\s*>)`)
	cdataParts          = jstext.MustCompileRegexp(`^(\s*<!\[CDATA\[)([\s\S]*?)(\s*\]\]>\s*)$`)
	admxDataElement     = jstext.MustCompileRegexp(`(?i)<data\b(?:[^>"']|"[^"]*"|'[^']*')*>`)
	admxDataElementID   = jstext.MustCompileRegexp(`(?i)\sid\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	escapedDataID       = jstext.MustCompileRegexp(`(?i)\sid\s*=\s*(?:"([^"]*)"|'([^']*)'|&quot;(.*?)&quot;)`)
	trailingWhitespace  = jstext.MustCompileRegexp(`\s*$`)
	unescapeEntities    = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'")
	escapeAttributeText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
)

// dataIDsIn is the ids of an ADMX fragment's <data> elements.  An escaped one is read when escaped says so.
func dataIDsIn(fragment string, escaped bool) []string {
	pattern := admxDataElementID
	if escaped {
		pattern = escapedDataID
	}
	var ids []string
	for _, element := range admxDataElement.FindAllString(fragment, -1) {
		match := pattern.FindStringSubmatch(element)
		for _, id := range match[min(len(match), 1):] {
			if id != "" {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids
}

// withADMXDataDefaults is a Windows profile with a <data> element, set to its Group Policy default, for each element an
// enabled ADMX-backed policy leaves out, and notes on what was set and what couldn't be.
//
// Windows needs a <data> element for every element of an enabled ADMX-backed policy, optional ones included, and
// rejects the policy with a 500 without one: Firefox's HomepageURL fails without HomepageLocked.  A request names the
// values the admin cares about, so the rest are set to the value the Group Policy editor starts each one at, which is
// what enabling the policy there writes.  An element with no such value -- a required text box, a drop-down without a
// default item -- can only come from the request, so its absence is reported rather than filled.
func withADMXDataDefaults(reference *windowsReference, profile string) (string, []string) {
	// A policy takes the same elements in either scope, so the scope is left out of the comparison.
	nodesByLocURI := map[string]*cspNode{}
	for _, nodes := range [][]cspNode{reference.nodes, reference.admxNodes} {
		for i := range nodes {
			if len(nodes[i].ADMXElements) > 0 {
				nodesByLocURI[comparableLocURI(nodes[i].LocURI)] = &nodes[i]
			}
		}
	}

	type defaultSet struct {
		element admxElement
		value   string
	}
	var defaultsSet []defaultSet
	var elementsWithoutADefault []string
	profile = cspItem.ReplaceAllStringFunc(profile, func(item string) string {
		locURI := firstSubmatch(cspItemLocURI, item)
		node := nodesByLocURI[comparableLocURI(locURI)]
		if node == nil {
			return item
		}
		dataAt := firstDataElement.FindStringSubmatchIndex(item)
		if dataAt == nil {
			return item
		}
		openingTag, data, closingTag := item[dataAt[2]:dataAt[3]], item[dataAt[4]:dataAt[5]], item[dataAt[6]:dataAt[7]]
		cdata := cdataParts.FindStringSubmatch(data)
		fragment := unescapeEntities.Replace(data)
		fragment = strings.ReplaceAll(fragment, "&amp;", "&")
		if cdata != nil {
			fragment = cdata[2]
		}
		if !enabledFragment.MatchString(fragment) {
			return item
		}
		givenIDs := dataIDsIn(fragment, false)
		// A fragment with an id the policy doesn't define fails whatever is added, and is already noted.
		if slices.ContainsFunc(givenIDs, func(id string) bool {
			return !slices.ContainsFunc(node.ADMXElements, func(element admxElement) bool { return element.ID == id })
		}) {
			return item
		}
		policyName := lastTwoSegments(locURI)
		var added strings.Builder
		for _, element := range node.ADMXElements {
			if slices.Contains(givenIDs, element.ID) {
				continue
			}
			if element.DefaultValue == nil {
				elementsWithoutADefault = append(elementsWithoutADefault, policyName+": "+element.ID)
				continue
			}
			fmt.Fprintf(&added, `<data id="%s" value="%s"/>`, element.ID, escapeAttributeText.Replace(*element.DefaultValue))
			defaultsSet = append(defaultsSet, defaultSet{element: element, value: *element.DefaultValue})
		}
		if added.Len() == 0 {
			return item
		}
		var withDefaults string
		if cdata != nil {
			withDefaults = openingTag + cdata[1] + cdata[2] + added.String() + cdata[3] + closingTag
		} else {
			// Outside CDATA the fragment's markup is escaped, so what is added to it is escaped once more.
			trailing := trailingWhitespace.FindString(data)
			withDefaults = openingTag + strings.TrimSuffix(data, trailing) + escapeXML(added.String()) + trailing + closingTag
		}
		return item[:dataAt[0]] + withDefaults + item[dataAt[1]:]
	})

	var notes []string
	// An unchecked box and an empty value change nothing, so only defaults that set something are named.
	var named []string
	for _, set := range defaultsSet {
		if set.value == "" || set.element.Type == "boolean" && set.value == "false" {
			continue
		}
		shown := set.value
		if set.element.Type == "enum" {
			if i := slices.IndexFunc(set.element.Items, func(item admxElementItem) bool { return item.Value == set.value }); i != -1 && set.element.Items[i].Label != "" {
				shown = set.element.Items[i].Label
			}
		}
		if text := set.element.ID + " = " + shown; !slices.Contains(named, text) {
			named = append(named, text)
		}
	}
	switch len(named) {
	case 0:
	case 1:
		notes = append(notes, "Windows rejects an ADMX policy that leaves out any of its values, so the one not asked for is set to its Group Policy default: "+named[0]+".")
	default:
		notes = append(notes, "Windows rejects an ADMX policy that leaves out any of its values, so the ones not asked for are set to their Group Policy defaults: "+strings.Join(named, ", ")+".")
	}
	elementsWithoutADefault = uniqueStrings(elementsWithoutADefault)
	switch len(elementsWithoutADefault) {
	case 0:
	case 1:
		notes = append(notes, fmt.Sprintf("Add the <data> element %s: it has no default, and the device rejects an ADMX policy that leaves one out.", elementsWithoutADefault[0]))
	default:
		notes = append(notes, fmt.Sprintf("Add the <data> elements %s: they have no default, and the device rejects an ADMX policy that leaves one out.", strings.Join(elementsWithoutADefault, ", ")))
	}
	return profile, notes
}

// uniqueStrings is the strings without repeats, in the order they first come.
func uniqueStrings(values []string) []string {
	var unique []string
	for _, value := range values {
		if !slices.Contains(unique, value) {
			unique = append(unique, value)
		}
	}
	return unique
}
