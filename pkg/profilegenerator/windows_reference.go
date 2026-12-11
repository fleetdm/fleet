package profilegenerator

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/schema"
)

// cspNode is a node from Microsoft's CSP reference, or a policy from a third-party ADMX template.
type cspNode struct {
	CSP                   string            `json:"csp"`
	Area                  string            `json:"area"`
	Name                  string            `json:"name"`
	LocURI                string            `json:"locUri"`
	Description           string            `json:"description"`
	Scopes                []string          `json:"scopes"`
	Format                string            `json:"format"`
	AccessType            string            `json:"accessType"`
	DefaultValue          *string           `json:"defaultValue"`
	AllowedValues         []cspAllowedValue `json:"allowedValues"`
	AllowedRange          *string           `json:"allowedRange"`
	DependsOn             *cspDependency    `json:"dependsOn"`
	MustBeWrappedInAtomic bool              `json:"mustBeWrappedInAtomic"`
	// RangeValueMeanings is what a range node's special values do, where Microsoft's page shows only the range.
	RangeValueMeanings map[string]string `json:"rangeValueMeanings"`
	Deprecated         bool              `json:"deprecated"`
	ADMXTemplate       string            `json:"admxTemplate"`
	// ADMXBacked is a Windows policy backed by an ADMX template.  Its ADMXElements are nil when the template wasn't
	// found, so which <data> elements it takes isn't known.
	ADMXBacked   bool          `json:"admxBacked"`
	ADMXElements []admxElement `json:"admxElements"`
}

type cspAllowedValue struct {
	Value       string `json:"value"`
	IsDefault   bool   `json:"isDefault"`
	Description string `json:"description"`
}

type cspDependency struct {
	LocURI       string  `json:"locUri"`
	AllowedValue *string `json:"allowedValue"`
}

// admxElement is a sub-option of an ADMX policy, set with a <data id="..." value="..."/> element.
type admxElement struct {
	Type  string            `json:"type"`
	ID    string            `json:"id"`
	Label string            `json:"label"`
	Items []admxElementItem `json:"items"`
	// The remaining fields describe the element's value, and are only rendered into the prompt.
	Min           *float64 `json:"min"`
	Max           *float64 `json:"max"`
	MaxLength     *float64 `json:"maxLength"`
	Required      bool     `json:"required"`
	ExplicitValue bool     `json:"explicitValue"`
	// NamedByValue is a list whose entries are named by their own values.
	NamedByValue bool `json:"namedByValue"`
	// DefaultValue is what the Group Policy editor starts the element at, or nil for one that can only come from the
	// request.
	DefaultValue *string `json:"defaultValue"`
}

type admxElementItem struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// admxTemplate is a third-party application's ADMX template, which a profile installs before setting its policies.
type admxTemplate struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"displayName"`
	Keywords      []string `json:"keywords"`
	VendorVersion string   `json:"vendorVersion"`
	AppName       string   `json:"appName"`
	Path          string   `json:"path"`
	InstallLocURI string   `json:"installLocUri"`
}

// windowsReference is the CSP reference and the ADMX templates, parsed once.
type windowsReference struct {
	nodes         []cspNode
	admxTemplates []admxTemplate
	admxNodes     []cspNode

	// For finding a node by LocURI, as nodeAt does.
	nodesByComparableLocURI map[string]*cspNode
	dynamicNodes            []dynamicCSPNode
	deprecatedNodePatterns  []*regexp.Regexp
	// nodeWords is each node's words for the keyword search, which don't depend on the request.
	nodeWords func() map[*cspNode][]string
}

// dynamicCSPNode is a node with a {Braced} segment, which matches any one segment.
type dynamicCSPNode struct {
	node    *cspNode
	pattern *regexp.Regexp
}

var loadWindowsReference = sync.OnceValues(func() (*windowsReference, error) {
	var nodeFile struct {
		Nodes []cspNode `json:"nodes"`
	}
	if err := json.Unmarshal(schema.WindowsCSPNodes(), &nodeFile); err != nil {
		return nil, err
	}
	var templateFile struct {
		Templates []admxTemplate `json:"templates"`
		Nodes     []cspNode      `json:"nodes"`
	}
	if err := json.Unmarshal(schema.WindowsADMXTemplates(), &templateFile); err != nil {
		return nil, err
	}
	reference := &windowsReference{
		nodes:                   nodeFile.Nodes,
		admxTemplates:           templateFile.Templates,
		admxNodes:               templateFile.Nodes,
		nodesByComparableLocURI: map[string]*cspNode{},
	}
	for i := range reference.nodes {
		node := &reference.nodes[i]
		pattern := comparableLocURIPattern(node.LocURI)
		if pattern != nil {
			reference.dynamicNodes = append(reference.dynamicNodes, dynamicCSPNode{node: node, pattern: pattern})
		} else {
			reference.nodesByComparableLocURI[comparableLocURI(node.LocURI)] = node
		}
		if node.Deprecated {
			if pattern == nil {
				pattern = regexp.MustCompile(`^` + regexp.QuoteMeta(comparableLocURI(node.LocURI)) + `$`)
			}
			reference.deprecatedNodePatterns = append(reference.deprecatedNodePatterns, pattern)
		}
	}
	reference.nodeWords = sync.OnceValue(func() map[*cspNode][]string {
		words := make(map[*cspNode][]string, len(reference.nodes)+len(reference.admxNodes))
		for _, nodes := range [][]cspNode{reference.nodes, reference.admxNodes} {
			for i := range nodes {
				words[&nodes[i]] = wordsOf(nodes[i].Name + " " + nodes[i].Description)
			}
		}
		return words
	})
	return reference, nil
})

var (
	deviceOrUserVendorPrefix = regexp.MustCompile(`(?i)^\./(?:Device|User)/Vendor/`)
	bracedSegment            = regexp.MustCompile(`\{[^}]+\}`)
)

// comparableLocURI is a LocURI without its ./Device or ./User scope, which the reference writes only for some CSPs, and
// without case.
func comparableLocURI(locURI string) string {
	return strings.ToLower(deviceOrUserVendorPrefix.ReplaceAllString(jstext.Trim(locURI), "./Vendor/"))
}

// comparableLocURIPattern matches the comparable LocURIs a dynamic node's LocURI stands for, or is nil for a LocURI
// with no {Braced} segment.
func comparableLocURIPattern(locURI string) *regexp.Regexp {
	key := comparableLocURI(locURI)
	if !bracedSegment.MatchString(key) {
		return nil
	}
	var pattern strings.Builder
	pattern.WriteString("^")
	last := 0
	for _, segment := range bracedSegment.FindAllStringIndex(key, -1) {
		pattern.WriteString(regexp.QuoteMeta(key[last:segment[0]]))
		pattern.WriteString(`[^/]+`)
		last = segment[1]
	}
	pattern.WriteString(regexp.QuoteMeta(key[last:]))
	pattern.WriteString("$")
	return regexp.MustCompile(pattern.String())
}

// nodeAt is the reference node at a LocURI, or nil.
func (r *windowsReference) nodeAt(locURI string) *cspNode {
	key := comparableLocURI(locURI)
	if node, ok := r.nodesByComparableLocURI[key]; ok {
		return node
	}
	for _, dynamic := range r.dynamicNodes {
		if dynamic.pattern.MatchString(key) {
			return dynamic.node
		}
	}
	return nil
}

// isDeprecated is whether a LocURI is at a node Microsoft deprecated.
func (r *windowsReference) isDeprecated(locURI string) bool {
	key := comparableLocURI(locURI)
	for _, pattern := range r.deprecatedNodePatterns {
		if pattern.MatchString(key) {
			return true
		}
	}
	return false
}
