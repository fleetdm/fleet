package profilegenerator

import (
	"embed"
	"fmt"
	"strings"
	"text/template"
)

// The prompt templates are copied from fleetdm.com's get-configuration-profile-generator-configuration.js with Fleet's
// settings, and must stay the same as the website's until fleetdm.com uses this package.  Each file ends with one
// newline that isn't part of the prompt, so an editor adding one can't change it.
//
//go:embed prompts/*.tmpl
var promptFiles embed.FS

var promptTemplates = func() *template.Template {
	templates := template.New("").Option("missingkey=error")
	entries, err := promptFiles.ReadDir("prompts")
	if err != nil {
		panic(err)
	}
	for _, entry := range entries {
		text, err := promptFiles.ReadFile("prompts/" + entry.Name())
		if err != nil {
			panic(err)
		}
		template.Must(templates.New(entry.Name()).Parse(strings.TrimSuffix(string(text), "\n")))
	}
	return templates
}()

// renderPrompt is a prompt template filled in.
func renderPrompt(name string, data any) string {
	var b strings.Builder
	if err := promptTemplates.ExecuteTemplate(&b, name, data); err != nil {
		// The templates and the data they're given are both fixed in this package, so this is a bug.
		panic(err)
	}
	return b.String()
}

// systemPromptFor is the system prompt that generates a profile.
func systemPromptFor(description string, references []string, providedSchemaDescription, providedSchema string, rules []string, responseShape string) string {
	var provided string
	if providedSchema != "" {
		provided = renderPrompt("provided-schema.tmpl", map[string]string{"Description": providedSchemaDescription, "Schema": providedSchema})
	}
	numbered := make([]string, 0, len(rules))
	for i, rule := range rules {
		numbered = append(numbered, fmt.Sprintf("%d. %s", i+1, rule))
	}
	return renderPrompt("system.tmpl", map[string]string{
		"Description":    description,
		"References":     strings.Join(references, "\n    - "),
		"ProvidedSchema": provided,
		"Rules":          strings.Join(numbered, "\n    "),
		"ResponseShape":  responseShape,
	})
}

// userPromptFor is the user prompt that generates a profile, with the UUIDs a .mobileconfig's payloads can reference
// each other by.
func userPromptFor(description, instructions string, payloadUUIDs []string) string {
	var uuids string
	if len(payloadUUIDs) > 0 {
		uuids = renderPrompt("mobileconfig-uuids.tmpl", map[string]string{"UUIDs": "- " + strings.Join(payloadUUIDs, "\n    - ")})
	}
	return renderPrompt("user.tmpl", map[string]string{"Description": description, "Instructions": instructions, "UUIDs": uuids})
}
