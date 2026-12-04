package profilegenerator

import (
	"regexp"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

// Helpers for the builders' tests, ported with them from fleetdm.com's profile-builders.test.js.

var (
	cdataOrDeclaration = regexp.MustCompile(`(?s)<!\[CDATA\[.*?\]\]>|<\?.*?\?>|<!DOCTYPE[^>]*>`)
	xmlTag             = regexp.MustCompile(`<(/?)([A-Za-z_][\w.:-]*)((?:\s+[\w:.-]+\s*=\s*(?:"[^"<]*"|'[^'<]*'))*)\s*(/?)>`)
	bareAmpersand      = regexp.MustCompile(`&(?:amp|lt|gt|quot|apos|#\d+|#x[0-9a-fA-F]+);`)
	knownEntity        = regexp.MustCompile(`&(?:amp|lt|gt|quot|apos);`)
)

// whyNotWellFormed is what is wrong with a document's tags, or empty for a well-formed document.  CDATA sections,
// processing instructions, and the DOCTYPE are skipped, and a bare & outside them must start an entity.
func whyNotWellFormed(xml string) string {
	text := cdataOrDeclaration.ReplaceAllString(xml, "")
	var openTags []string
	last := 0
	for _, match := range xmlTag.FindAllStringSubmatchIndex(text, -1) {
		between := text[last:match[0]]
		if strings.Contains(between, "<") || strings.Contains(bareAmpersand.ReplaceAllString(between, ""), "&") {
			return "stray markup before " + text[match[0]:match[1]]
		}
		last = match[1]
		isClosing, name, isSelfClosing := text[match[2]:match[3]] != "", text[match[4]:match[5]], text[match[8]:match[9]] != ""
		switch {
		case isClosing:
			if len(openTags) == 0 || openTags[len(openTags)-1] != name {
				return "</" + name + "> closes something else"
			}
			openTags = openTags[:len(openTags)-1]
		case !isSelfClosing:
			openTags = append(openTags, name)
		}
	}
	if strings.ContainsAny(knownEntity.ReplaceAllString(text[last:], ""), "<&") {
		return "stray markup after the last tag"
	}
	if len(openTags) > 0 {
		return "<" + openTags[len(openTags)-1] + "> is never closed"
	}
	return ""
}

// appearsInOrder is whether every substring appears in text, in the order given.
func appearsInOrder(text string, substrings ...string) bool {
	for _, substring := range substrings {
		at := strings.Index(text, substring)
		if at == -1 {
			return false
		}
		text = text[at+len(substring):]
	}
	return true
}

// mustParseJSON is JSON from a test, as the model would return it.
func mustParseJSON(s string) jsjson.Value {
	v, err := jsjson.Parse([]byte(s))
	if err != nil {
		panic(err)
	}
	return v
}

func withoutWhitespace(s string) string { return jstext.WithoutSpaces(s) }
