package profilegenerator

import (
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

// Windows is the one profile type whose settings were never provided, only pointed at: the model was given a
// documentation URL it can't open and asked to recall node paths, formats and polarities from memory, and it recalled
// them wrong often enough that CSP passed 12/45 of its cases where the two types with a provided schema passed ~90%.
// The whole table renders to ~310KB, too much to put in front of the model that writes the profile, so the areas a
// request needs are looked up first and only those go in.

const windowsProfileDescription = "CSP profile that enforces OS settings on Windows devices"

var (
	// The MDM uses these CSPs to manage the device itself, so a profile that writes to them can cut the device off from
	// its MDM.  An AppLocker policy is merged with every other one on the device, which the generator can't see, so the
	// rules it writes can block every app or undo an allow-list.
	cspsAProfileMustNotWrite = []string{"DMClient", "DMAcc", "EnrollmentStatusTracking", "AppLocker"}

	// Chrome publishes each policy twice, once enforced and once under *_recommended as a default the user can change.
	// Offered both, the lookup named the recommended twin for "make Chrome reopen the last session", so it is only
	// offered when the request asks for a default.
	asksForADefault          = regexp.MustCompile(`\b(recommend\w*|default|suggest\w*|user can change|users can change)\b`)
	recommendedPolicy        = regexp.MustCompile(`_recommended(~|$)`)
	execAccess               = regexp.MustCompile(`Exec`)
	addOrReplaceAccess       = regexp.MustCompile(`Add|Replace`)
	settableAccess           = regexp.MustCompile(`Add|Replace|Exec`)
	lowerToUpper             = regexp.MustCompile(`([a-z])([A-Z])`)
	notAWordCharacter        = regexp.MustCompile(`[^a-z0-9]+`)
	wordSuffix               = regexp.MustCompile(`(ing|ed|es|s)$`)
	genericValue             = jstext.MustCompileRegexp(`(?i)^(disabled|enabled|allowed|not allowed|allow|block|blocked|off|on|true|false|disable|enable|not configured)\.?$`)
	mentionsRemovableStorage = jstext.MustCompileRegexp(`(?i)\b(usb|removable)\b`)
	mentionsBluetooth        = jstext.MustCompileRegexp(`(?i)\b(bluetooth|bt)\b`)
	descriptionBoilerplate   = jstext.MustCompileRegexp(`(?i)^This (?:policy setting|policy|setting) (?:determines|specifies|controls|allows you to (?:specify|configure)|lets you (?:specify|configure)|configures|enables or disables|allows or disallows)(?: whether(?: or not)?)?\s*`)
	trailingPartialWord      = jstext.MustCompileRegexp(`\s+\S*$`)
	trailingPeriod           = regexp.MustCompile(`\.$`)
	trailingPunctuation      = regexp.MustCompile(`[,;:]$`)
	whitespaceRun            = jstext.MustCompileRegexp(`\s+`)
)

// Weighted by rarity in the keyword search, so a word that appears in hundreds of nodes counts for little, and these
// count for nothing.
var wordsThatSayNothing = []string{"the", "and", "for", "from", "with", "without", "this", "that", "these", "those", "into", "over", "under", "when", "where", "which", "while", "what", "how", "any", "all", "can", "cannot", "not", "only", "also", "than", "then", "them", "they", "their", "there", "here", "has", "have", "had", "was", "were", "been", "being", "are", "its", "let", "allow", "enable", "disable", "turn", "off", "set", "setting", "policy", "configure", "device", "user", "windows", "microsoft", "value", "specify", "whether", "determine", "control", "option", "feature", "stop", "people", "machine", "sure"}

// windowsAreaIndex is the nodes a request's profile can set, in groups: Policy CSP nodes by area, and every other CSP
// as one group named "<Name> CSP".
type windowsAreaIndex struct {
	reference *windowsReference
	nodes     []*cspNode
	// areas is the group names in the order their first node comes in.
	areas       []string
	nodesByArea map[string][]*cspNode
	// templateIDsTheRequestNames is the third-party ADMX templates whose app the request names.
	templateIDsTheRequestNames []string
}

func areaOf(node *cspNode) string {
	if node.CSP == "Policy" {
		return node.Area
	}
	return node.CSP + " CSP"
}

// windowsAreaIndexFor is the groups of nodes a profile for these instructions can set.
func (r *windowsReference) windowsAreaIndexFor(instructions string) windowsAreaIndex {
	index := windowsAreaIndex{reference: r, nodesByArea: map[string][]*cspNode{}}
	lowercaseInstructions := strings.ToLower(instructions)
	// A template's policies are offered only when the request names its app.  They share most of their words with
	// Windows' own (Firefox has a DisableTelemetry beside System/AllowTelemetry), and a request that names no app is
	// asking about Windows, so offering them there only gives the lookup and the keyword search a lookalike to pick.
	for _, template := range r.admxTemplates {
		if slices.ContainsFunc(template.Keywords, func(keyword string) bool {
			return regexp.MustCompile(`\b` + regexp.QuoteMeta(keyword) + `\b`).MatchString(lowercaseInstructions)
		}) {
			index.templateIDsTheRequestNames = append(index.templateIDsTheRequestNames, template.ID)
		}
	}
	requestAsksForADefault := asksForADefault.MatchString(lowercaseInstructions)

	canSet := func(node *cspNode) bool {
		if slices.Contains(cspsAProfileMustNotWrite, node.CSP) {
			return false
		}
		// Fleet accepts <Exec> only for its own certificate commands, so a node that can only be executed is unusable.
		if execAccess.MatchString(node.AccessType) && !addOrReplaceAccess.MatchString(node.AccessType) {
			return false
		}
		if node.ADMXTemplate != "" {
			return slices.Contains(index.templateIDsTheRequestNames, node.ADMXTemplate) && (requestAsksForADefault || !recommendedPolicy.MatchString(node.Area))
		}
		// A standalone CSP's Get-only nodes are dropped, since no profile can set them: DevDetail, DeviceStatus and
		// the other inventory CSPs are nothing but, and they are half of the largest CSPs.
		return node.CSP == "Policy" || settableAccess.MatchString(node.AccessType)
	}
	add := func(node *cspNode) {
		if !canSet(node) {
			return
		}
		index.nodes = append(index.nodes, node)
		area := areaOf(node)
		if _, ok := index.nodesByArea[area]; !ok {
			index.areas = append(index.areas, area)
		}
		index.nodesByArea[area] = append(index.nodesByArea[area], node)
	}
	for i := range r.nodes {
		add(&r.nodes[i])
	}
	for i := range r.admxNodes {
		add(&r.admxNodes[i])
	}
	return index
}

func (index windowsAreaIndex) templateOf(area string) *admxTemplate {
	nodes := index.nodesByArea[area]
	if len(nodes) == 0 {
		return nil
	}
	for i := range index.reference.admxTemplates {
		if index.reference.admxTemplates[i].ID == nodes[0].ADMXTemplate {
			return &index.reference.admxTemplates[i]
		}
	}
	return nil
}

// lookupPrompts is the system prompt of the request that picks the areas a profile needs, cached and uncached, and the
// prompt.
//
// The index lists node names rather than area names, deliberately.  Picking from area names alone was measured at
// 10/27 on the generator's csp cases, against 21/27 for picking from node names: Microsoft's area naming doesn't follow
// from what a policy does, so an area-name index asks the model to recall the taxonomy.  Windows' own groups render to
// ~140KB, identical on every request, which is what lets them be cached.  A third-party template's groups depend on
// which apps the request names, so they go after the cached part.
func (index windowsAreaIndex) lookupPrompts(instructions string) (cached, uncached, prompt string) {
	var windowsLines, templateLines []string
	for _, area := range index.areas {
		var names []string
		for _, node := range index.nodesByArea[area] {
			// A standalone CSP's interior nodes are left out, since the leaves under them already spell out the path.
			if (node.CSP == "Policy" || node.Format != "node") && !slices.Contains(names, node.Name) {
				names = append(names, node.Name)
			}
		}
		sort.Strings(names)
		if template := index.templateOf(area); template != nil {
			templateLines = append(templateLines, area+" ("+template.DisplayName+" template): "+strings.Join(names, " "))
		} else {
			windowsLines = append(windowsLines, area+": "+strings.Join(names, " "))
		}
	}
	cached = renderPrompt("windows-area-lookup.tmpl", map[string]string{"Groups": strings.Join(windowsLines, "\n")})
	if len(templateLines) > 0 {
		uncached = renderPrompt("windows-area-lookup-third-party.tmpl", map[string]string{"Groups": strings.Join(templateLines, "\n")})
	}
	prompt = renderPrompt("windows-area-lookup-prompt.tmpl", map[string]string{"Instructions": instructions})
	return cached, uncached, prompt
}

// areasToProvide is the areas whose nodes the model that writes the profile is shown: the ones the lookup named, and
// the ones a keyword search finds that it missed.  lookupAnswer is nil when the lookup failed.
func (index windowsAreaIndex) areasToProvide(lookupAnswer *jsjson.Value, instructions string) []string {
	var provided []string
	// Filtered against the real area names rather than trusted: the model invents plausible ones (Telemetry, WinLogon,
	// WindowsStore are all things it has asked for and none of them exist).
	if lookupAnswer != nil {
		if picked, ok := lookupAnswer.Get("areas"); ok && picked.Kind == jsjson.Array {
			for _, candidate := range picked.Items {
				// The "(<App> template)" label the lookup sometimes copies from the index is cut off.
				name, _, _ := strings.Cut(jsjson.ToString(candidate), " (")
				name = jstext.Trim(name)
				for _, area := range index.areas {
					if strings.EqualFold(area, name) {
						if !slices.Contains(provided, area) {
							provided = append(provided, area)
						}
						break
					}
				}
			}
		}
	}

	// A keyword search over every node's name and description, to catch what the lookup misses: areas whose names
	// sound unrelated to the request even though their descriptions use its words.  Up to two of the best-scoring
	// areas the lookup didn't name are added, when they score close to the best match.
	type nodeWords struct {
		node  *cspNode
		words []string
	}
	wordsByNode := make([]nodeWords, 0, len(index.nodes))
	nodeCountByWord := map[string]int{}
	allNodeWords := index.reference.nodeWords()
	for _, node := range index.nodes {
		words := allNodeWords[node]
		wordsByNode = append(wordsByNode, nodeWords{node: node, words: words})
		for _, word := range words {
			nodeCountByWord[word]++
		}
	}
	requestWords := wordsOf(instructions)
	bestScoreByArea := map[string]float64{}
	var scoredAreas []string
	for _, entry := range wordsByNode {
		var score float64
		for _, word := range requestWords {
			if slices.Contains(entry.words, word) {
				score += math.Log(float64(len(wordsByNode)) / float64(1+nodeCountByWord[word]))
			}
		}
		area := areaOf(entry.node)
		if _, ok := bestScoreByArea[area]; !ok {
			scoredAreas = append(scoredAreas, area)
		}
		bestScoreByArea[area] = math.Max(bestScoreByArea[area], score)
	}
	areasBySearch := slices.Clone(scoredAreas)
	sort.SliceStable(areasBySearch, func(i, j int) bool { return bestScoreByArea[areasBySearch[i]] > bestScoreByArea[areasBySearch[j]] })
	var topScore, bestScoreTheLookupFound float64
	if len(areasBySearch) > 0 {
		topScore = bestScoreByArea[areasBySearch[0]]
	}
	for _, area := range provided {
		bestScoreTheLookupFound = math.Max(bestScoreTheLookupFound, bestScoreByArea[area])
	}
	// Added only on a strong match that the lookup's own areas lack.  Every miss this fixes scores 18 or more; a vague
	// request matches nothing in particular, and there the added areas were lookalikes that displaced the right node.
	if topScore >= 12 && bestScoreTheLookupFound < 0.9*topScore {
		var added []string
		for _, area := range areasBySearch {
			if len(added) < 2 && !slices.Contains(provided, area) && bestScoreByArea[area] >= 0.6*topScore {
				added = append(added, area)
			}
		}
		provided = append(provided, added...)
	}

	// A request that names an app is about that app, so when neither the lookup nor the search provided any of its
	// template's groups, the template's best match is added rather than leaving the model to recall a third-party path.
	for _, templateID := range index.templateIDsTheRequestNames {
		var templateAreas []string
		for _, node := range index.nodes {
			if node.ADMXTemplate == templateID && !slices.Contains(templateAreas, node.Area) {
				templateAreas = append(templateAreas, node.Area)
			}
		}
		if slices.ContainsFunc(templateAreas, func(area string) bool { return slices.Contains(provided, area) }) {
			continue
		}
		for _, area := range areasBySearch {
			if slices.Contains(templateAreas, area) && bestScoreByArea[area] > 0 {
				provided = append(provided, area)
				break
			}
		}
	}

	// A PIN rule asked of PassportForWork without a tenant ID is met with the device lock's nodes instead, so the model
	// is shown them too.
	if slices.Contains(provided, "PassportForWork CSP") && !slices.Contains(provided, "DeviceLock") {
		provided = append(provided, "DeviceLock")
	}
	// A USB storage block needs ADMX_RemovableStorage's deny-all policy (see the USB storage rule), which the lookup
	// leaves out about one time in six, and then the model falls back to Storage's write-only block.
	if mentionsRemovableStorage.MatchString(instructions) && !slices.Contains(provided, "ADMX_RemovableStorage") {
		provided = append(provided, "ADMX_RemovableStorage")
	}
	// The Bluetooth area only covers discovery and pairing: the switch for the radio is in Connectivity, which the lookup
	// sometimes leaves out.  Not added to an empty list, which would hold the model to Connectivity's nodes and make it
	// decline the request's other settings.
	involvesBluetooth := slices.Contains(provided, "Bluetooth") || mentionsBluetooth.MatchString(instructions)
	if involvesBluetooth && len(provided) > 0 && !slices.Contains(provided, "Connectivity") {
		provided = append(provided, "Connectivity")
	}
	return provided
}

// wordsOf is the words the keyword search compares: split at case changes and underscores, longer than two letters,
// without common suffixes, and without words that say nothing.
func wordsOf(text string) []string {
	text = strings.ToLower(strings.ReplaceAll(lowerToUpper.ReplaceAllString(text, "${1} ${2}"), "_", " "))
	var words []string
	for _, word := range notAWordCharacter.Split(text, -1) {
		if len(word) <= 2 {
			continue
		}
		if word = wordSuffix.ReplaceAllString(word, ""); !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	return slices.DeleteFunc(words, func(word string) bool { return slices.Contains(wordsThatSayNothing, word) })
}

// windowsSchema is the nodes of the provided areas as the model is shown them, and the third-party templates among
// them.
func (index windowsAreaIndex) windowsSchema(provided []string) (schema string, admxTemplatesProvided []string) {
	for _, area := range provided {
		if template := index.templateOf(area); template != nil && !slices.Contains(admxTemplatesProvided, template.ID) {
			admxTemplatesProvided = append(admxTemplatesProvided, template.ID)
		}
	}

	var lines []string
	// Rendered in area order, off a copy: the areas go back to the caller in the order the lookup named them.
	for _, area := range slices.Sorted(slices.Values(provided)) {
		if template := index.templateOf(area); template != nil {
			lines = append(lines, area+"  ("+template.DisplayName+" template)")
		} else if !strings.HasSuffix(area, " CSP") && slices.ContainsFunc(index.areas, func(other string) bool { return strings.EqualFold(other, area+" CSP") }) {
			// Six names are both a Policy area and a standalone CSP (Accounts, BitLocker, CloudDesktop, Defender,
			// Update, WiFi).  Given the bare area name, the model built the standalone CSP's path for a Policy node, so
			// those areas spell theirs out.
			lines = append(lines, area+"  (Policy CSP area: ./Device/Vendor/MSFT/Policy/Config/"+area+"/<NodeName>)")
		} else {
			lines = append(lines, area)
		}

		nodes := slices.Clone(index.nodesByArea[area])
		sortKey := func(node *cspNode) string {
			if node.CSP == "Policy" {
				return node.Name
			}
			return node.LocURI
		}
		sort.SliceStable(nodes, func(i, j int) bool { return sortKey(nodes[i]) < sortKey(nodes[j]) })
		for _, node := range nodes {
			lines = append(lines, "  "+strings.Join(nodeLineParts(node), " "))
		}
	}

	groups := slices.Sorted(slices.Values(index.areas))
	counts := make([]string, 0, len(groups))
	for _, area := range groups {
		counts = append(counts, area+"("+strconv.Itoa(len(index.nodesByArea[area]))+")")
	}
	return strings.Join(lines, "\n") + "\n\nAll groups: " + strings.Join(counts, " "), admxTemplatesProvided
}

// nodeLineParts is a node's line in the schema:
// <NodeName or LocURI> <format> [flags] [values, range or default] [dependency] [-- what it does]
func nodeLineParts(node *cspNode) []string {
	// A standalone CSP's paths follow no single pattern, so its nodes are listed by full LocURI, which also carries the
	// scope that @User marks on a Policy node.
	parts := []string{node.LocURI, node.Format}
	if node.CSP == "Policy" {
		parts[0] = node.Name
		if !slices.Contains(node.Scopes, "Device") {
			parts = append(parts, "@User")
		}
	}
	if node.Deprecated {
		parts = append(parts, "deprecated")
	}
	if node.MustBeWrappedInAtomic {
		parts = append(parts, "atomic")
	}
	switch {
	case len(node.AllowedValues) > 0:
		// Six is enough for every boolean and every small enum.  The handful of nodes with longer value lists are ones
		// whose meaning a line of prompt was never going to settle anyway.
		values := make([]string, 0, 6)
		for _, allowed := range node.AllowedValues[:min(len(node.AllowedValues), 6)] {
			summarized := trailingPunctuation.ReplaceAllString(jstext.Trim(jstext.Trunc(whitespaceRun.ReplaceAllString(firstClause(allowed.Description), " "), 52, "")), "")
			isDefault := ""
			if allowed.IsDefault {
				isDefault = "*"
			}
			values = append(values, allowed.Value+isDefault+"="+summarized)
		}
		parts = append(parts, strings.Join(values, " "))
	case node.AllowedRange != nil:
		rangePart := "range=" + *node.AllowedRange
		if node.DefaultValue != nil {
			rangePart += " d=" + *node.DefaultValue
		}
		parts = append(parts, rangePart)
		for _, value := range slices.Sorted(maps.Keys(node.RangeValueMeanings)) {
			parts = append(parts, value+"="+node.RangeValueMeanings[value])
		}
	case node.DefaultValue != nil:
		parts = append(parts, "d="+*node.DefaultValue)
	}
	if node.DependsOn != nil {
		// A node that depends on several nodes publishes their LocURIs space-separated, with their values in the same
		// order.
		locURIs := whitespaceRun.Split(jstext.Trim(node.DependsOn.LocURI), -1)
		var values []string
		if node.DependsOn.AllowedValue != nil {
			values = whitespaceRun.Split(jstext.Trim(*node.DependsOn.AllowedValue), -1)
		}
		for i, locURI := range locURIs {
			part := "needs " + lastTwoSegments(locURI)
			switch {
			case len(values) == len(locURIs):
				part += "=" + values[i]
			case node.DependsOn.AllowedValue != nil:
				part += "=" + *node.DependsOn.AllowedValue
			}
			parts = append(parts, part)
		}
	}
	// An ADMX-backed policy takes <data> elements rather than a single value, so its line shows the fragment that
	// enables it.
	if node.ADMXElements != nil {
		parts = append(parts, admxFragment(node.ADMXElements))
	} else if node.ADMXBacked {
		// Its .admx wasn't in Windows' templates, so which <data> elements it takes isn't known.
		parts = append(parts, "admx")
	}
	// What the node does, only where its values don't already say.  First sentence only, since longer lines have
	// pulled the model towards whichever node shares a word with the request.
	valuesAreGeneric := !slices.ContainsFunc(node.AllowedValues, func(allowed cspAllowedValue) bool {
		return !genericValue.MatchString(jstext.Trim(allowed.Description))
	})
	if node.Description != "" && valuesAreGeneric {
		// Microsoft's boilerplate opening goes first: it is a third of the sentence and identical across lookalikes, so
		// a length cap would otherwise cut exactly the words that tell them apart.
		sentence := descriptionBoilerplate.ReplaceAllString(firstSentence(node.Description), "")
		if jstext.Len(sentence) > 140 {
			sentence = trailingPartialWord.ReplaceAllString(jstext.Slice(sentence, 140), "") + "…"
		}
		parts = append(parts, "-- "+sentence)
	}
	return parts
}

// admxFragment is the fragment that enables an ADMX-backed policy, Windows' own or a template's, with a {placeholder} for each value, e.g.
// <enabled/><data id="HomepageLocation" value="{text: Home page URL}"/>.  Each placeholder carries the element's label,
// the text beside it in the Group Policy editor, which is often the only thing saying what an element is for.
func admxFragment(elements []admxElement) string {
	var b strings.Builder
	b.WriteString("<enabled/>")
	for _, element := range elements {
		var shape string
		switch element.Type {
		case "enum":
			// An enum's choices as value=label pairs, e.g. {5=Open New Tab Page|1=Restore the last session}.
			choices := make([]string, 0, len(element.Items))
			for _, item := range element.Items {
				choices = append(choices, item.Value+"="+jstext.Trunc(whitespaceRun.ReplaceAllString(item.Label, " "), 40, "..."))
			}
			shape = strings.Join(choices, "|")
		case "decimal", "longDecimal":
			shape = "number"
			if element.Min != nil || element.Max != nil {
				shape = "number " + optionalNumber(element.Min) + "-" + optionalNumber(element.Max)
			}
		case "list":
			// What names a list's entries take: the request's, their own values, or 1, 2, 3.
			switch {
			case element.ExplicitValue:
				shape = "list of name,value"
			case element.NamedByValue:
				shape = "list of value,value"
			default:
				shape = "list"
			}
		case "text":
			shape = "text"
			if element.MaxLength != nil {
				shape = "text max " + jsjson.NumberString(*element.MaxLength)
			}
		default:
			shape = element.Type
		}
		label := ""
		if element.Label != "" {
			label = ": " + jstext.Trunc(element.Label, 60, "...")
		}
		b.WriteString(`<data id="` + element.ID + `" value="{` + shape + label + `}"/>`)
		// The model must keep an element with no default, since nothing fills it in.
		if element.DefaultValue == nil {
			b.WriteString("*")
		}
	}
	return b.String()
}

func optionalNumber(n *float64) string {
	if n == nil {
		return ""
	}
	return jsjson.NumberString(*n)
}

// firstClause is an allowed value's description up to the end of its first sentence, without the period.
func firstClause(description string) string {
	description = trailingPeriod.ReplaceAllString(jstext.Trim(description), "")
	for i := 1; i+1 < len(description); i++ {
		if description[i] == '.' && description[i-1] >= 'a' && description[i-1] <= 'z' && jstext.IsSpace(firstRune(description[i+1:])) {
			return description[:i]
		}
	}
	return description
}

// firstSentence is a node's description up to the end of its first sentence: a period after a lowercase letter, digit,
// or parenthesis, then spaces and a capital letter.
func firstSentence(description string) string {
	for i := 1; i < len(description); i++ {
		if description[i] != '.' || !(description[i-1] >= 'a' && description[i-1] <= 'z' || description[i-1] >= '0' && description[i-1] <= '9' || description[i-1] == ')') {
			continue
		}
		rest := description[i+1:]
		spaces := strings.TrimLeftFunc(rest, jstext.IsSpace)
		if len(spaces) < len(rest) && spaces != "" && spaces[0] >= 'A' && spaces[0] <= 'Z' {
			return description[:i+1]
		}
	}
	return description
}

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

// windowsPrompts is the system and user prompts that generate a Windows profile, given the areas whose nodes the
// model is shown.
func (index windowsAreaIndex) windowsPrompts(instructions string, provided []string) (system, user string, admxTemplatesProvided []string) {
	references := []string{windowsReferenceWithoutNodes}
	rules := windowsRules
	var schemaDescription, schema string
	if len(provided) > 0 {
		schema, admxTemplatesProvided = index.windowsSchema(provided)
		// Every element type encodes its value differently, which is where a fragment goes wrong.
		takesADMXValues := slices.ContainsFunc(provided, func(area string) bool {
			return slices.ContainsFunc(index.nodesByArea[area], func(node *cspNode) bool { return len(node.ADMXElements) > 0 })
		})
		schemaDescription = renderPrompt("windows-provided-schema.tmpl", map[string]bool{"ADMXValues": takesADMXValues})
		if len(admxTemplatesProvided) > 0 {
			schemaDescription += renderPrompt("windows-provided-schema-admx.tmpl", nil)
		}
		references = []string{windowsReferenceWithNodes}
		rules = []string{windowsRuleListIsAuthoritative}
		if len(admxTemplatesProvided) > 0 {
			rules = append(rules, windowsRuleNoADMXInstall)
		}
		rules = append(rules, windowsRules...)
		if slices.Contains(provided, "DeviceLock") {
			rules = append(rules, windowsRuleDeviceLockPasswords, windowsRuleAccountLockout)
		}
		if slices.Contains(provided, "PassportForWork CSP") {
			rules = append(rules, windowsRulePassportForWork)
		}
		if slices.Contains(provided, "ADMX_W32Time") || slices.Contains(provided, "MixedReality") {
			rules = append(rules, windowsRuleTimeServer)
		}
		if slices.Contains(provided, "ADMX_ControlPanelDisplay") {
			rules = append(rules, windowsRuleWallpaperLock)
		}
		if slices.Contains(provided, "UserRights") {
			rules = append(rules, windowsRuleUserRights)
		}
	}
	allRules := slices.Concat(sharedRules, rules, fleetRules, windowsFleetRules, deliveryNotesRules)
	system = systemPromptFor(windowsProfileDescription, references, schemaDescription, schema, allRules, renderPrompt("windows-response-shape.tmpl", nil))
	return system, userPromptFor(windowsProfileDescription, instructions, nil), admxTemplatesProvided
}
