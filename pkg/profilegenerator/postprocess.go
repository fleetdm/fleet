package profilegenerator

import (
	"regexp"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
)

// ProfileType is the kind of document a generated profile is.
type ProfileType string

const (
	ProfileTypeMobileconfig ProfileType = "mobileconfig"
	ProfileTypeDDM          ProfileType = "ddm"
	ProfileTypeCSP          ProfileType = "csp"
	ProfileTypeAndroid      ProfileType = "android"
)

// jsSpace is what \s matches in JavaScript, which, unlike Go's \s, includes Unicode spaces.
const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	lineBreakAfterMarkup  = regexp.MustCompile(`>\\n`)
	lineBreakBeforeMarkup = regexp.MustCompile(`\\n([ \t]*<)`)

	markdownLink      = regexp.MustCompile(`(?i)\[([^\]]+)\]\((?:https?://|www\.)[^)]*\)`)
	bareLink          = regexp.MustCompile(`(?i)[` + jsSpace + `]*\(?(?:https?://|www\.)[^` + jsSpace + `)]+\)?`)
	spaceBeforeStop   = regexp.MustCompile(`[` + jsSpace + `]+([.,;:])`)
	repeatedSpace     = regexp.MustCompile(`[` + jsSpace + `]{2,}`)
	propertyList      = regexp.MustCompile(`<plist[` + jsSpace + `>]`)
	cspCommandAtStart = regexp.MustCompile(`^[` + jsSpace + `]*<(?:Add|Replace|Exec|Atomic|Delete)[` + jsSpace + `>]`)
)

// withDoubleEscapedLineBreaksRepaired is a profile whose line breaks the model escaped twice, with real ones.
//
// The prompt asks for line breaks escaped as \n inside the JSON response, and the model sometimes escapes them twice,
// which leaves backslash-n sequences in the profile itself: a declaration that is no longer JSON, or a plist with stray
// text between its elements.  Only a profile with no real line break in it is touched, and a JSON profile only when it
// does not already parse, since a single-line value can legitimately hold a \n.  In XML, only a \n beside markup is a
// line break: one inside a value, as in C:\Program Files\nodejs, is text.
func withDoubleEscapedLineBreaksRepaired(content string, profileType ProfileType) string {
	if strings.Contains(content, "\n") || !strings.Contains(content, `\n`) {
		return content
	}
	if profileType == ProfileTypeDDM || profileType == ProfileTypeAndroid {
		if _, err := jsjson.Parse([]byte(content)); err == nil {
			return content
		}
		repaired, err := jsjson.Parse([]byte(strings.ReplaceAll(content, `\n`, "\n")))
		if err != nil {
			return content
		}
		return jsjson.Stringify(repaired, "  ")
	}
	content = lineBreakAfterMarkup.ReplaceAllString(content, ">\n")
	return lineBreakBeforeMarkup.ReplaceAllString(content, "\n${1}")
}

// withoutLinks is a decline reason without its links.
//
// Every page that shows a decline already links to the OS settings docs, so a reason links nowhere else.  Done here
// rather than asked of the model: a prompt rule about how to word a decline made the Android model decline requests it
// can meet.
func withoutLinks(reason string) string {
	reason = markdownLink.ReplaceAllString(reason, "${1}")
	reason = bareLink.ReplaceAllString(reason, "")
	reason = spaceBeforeStop.ReplaceAllString(reason, "${1}")
	reason = repeatedSpace.ReplaceAllString(reason, " ")
	return strings.TrimFunc(reason, isJSSpace)
}

// isJSSpace is whether String.prototype.trim removes r.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// doesContentMatchProfileType is whether generated content is the kind of document its profile type promises.
//
// Deliberately shallow: an MDM validates the document itself, and this only has to tell one profile type from another.
func doesContentMatchProfileType(content string, profileType ProfileType) bool {
	switch profileType {
	case ProfileTypeMobileconfig:
		return propertyList.MatchString(content)
	case ProfileTypeDDM, ProfileTypeAndroid:
		parsed, err := jsjson.Parse([]byte(content))
		if err != nil || parsed.Kind != jsjson.Object {
			return false
		}
		declarationType, ok := parsed.Get("Type")
		isString := ok && declarationType.Kind == jsjson.String
		if profileType == ProfileTypeDDM {
			return isString
		}
		// A declaration is a JSON object too.
		return !isString || !strings.HasPrefix(declarationType.String, "com.apple.")
	case ProfileTypeCSP:
		return cspCommandAtStart.MatchString(content)
	}
	return false
}
