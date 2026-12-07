package profilegenerator

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

// windowsProfile is a Windows CSP profile written from the commands the model chose.
type windowsProfile struct {
	Profile          string
	SettingsEnforced []EnforcedSetting
	DeliveryNotes    []string
	// UnusableCommands says why each command that couldn't be written wasn't.  A profile with any is not the one that
	// was asked for.
	UnusableCommands []string
}

// EnforcedSetting is a setting a generated profile enforces.
type EnforcedSetting struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type windowsCommandItem struct {
	verb, locURI, format string
	data                 *jsjson.Value
}

// The type names a model reaches for in place of a SyncML format.
var syncMLFormatsByAlias = map[string]string{"integer": "int", "boolean": "bool", "string": "chr"}

var syncMLFormats = []string{"b64", "bin", "bool", "chr", "date", "float", "int", "node", "null", "time", "xml"}

// Microsoft's DeviceLock reference: setting DevicePasswordEnabled to 0 resets MinDevicePasswordLength and
// MinDevicePasswordComplexCharacters, and setting AlphanumericDevicePasswordRequired resets them again, so a value
// written ahead of either one is lost.
var deviceLockNodesThatResetOthers = []string{"devicepasswordenabled", "alphanumericdevicepasswordrequired"}

var (
	scepEnroll         = regexp.MustCompile(`(?i)/ClientCertificateInstall/SCEP/[^/]+/Install/Enroll$`)
	policyVendorPrefix = regexp.MustCompile(`(?i)^\./(?:(?:Device|User)/)?Vendor/`)
	ingestedADMXPolicy = regexp.MustCompile(`(?i)/Policy/Config/[^/]+~Policy~`)
	deviceLockNode     = regexp.MustCompile(`(?i)/Policy/Config/DeviceLock/([^/]+)$`)
	wholeNumber        = regexp.MustCompile(`^-?[0-9]+$`)
	boolData           = regexp.MustCompile(`(?i)^(true|false|0|1)$`)
	trueData           = regexp.MustCompile(`(?i)^(true|1)$`)
	wrappedInCDATA     = regexp.MustCompile(`^[` + jstext.Space + `]*<!\[CDATA\[((?s:.*))\]\]>[` + jstext.Space + `]*$`)
	startOfLine        = regexp.MustCompile(`(?m)^`)
	serverToTrust      = regexp.MustCompile(`<ServerNames>[^<]|<TrustedRootCA`)
	userRightsNode     = regexp.MustCompile(`(?i)/Policy/Config/UserRights/[^/]+$`)
	escapedSeparator   = regexp.MustCompile(`(?i)&amp;#xF000;`)
)

// buildWindowsProfileFromCommands writes a Windows CSP profile from the commands chosen for it, taking each node's
// Format from Microsoft's CSP reference.  A command's own format is used only for a node the reference doesn't list.
//
// The model returns commands rather than the profile itself because most of the profile is markup -- Item, Meta,
// Target, CDATA, and a Wi-Fi network's whole WLAN profile -- and writing it out was most of a Windows profile's
// generation time.  Each Format comes from the reference rather than the model, which got int-or-bool wrong more than
// anything else, and a value that does not fit its node's Format makes the command unusable rather than being written.
func buildWindowsProfileFromCommands(reference *windowsReference, commands []jsjson.Value, atomic bool) windowsProfile {
	var built windowsProfile
	var items []windowsCommandItem
	isAtomic := atomic
	for _, command := range commands {
		command = jsjson.JSONCompatible(command)
		verbValue, hasVerb := command.Get("verb")
		wifi, hasWifi := command.Get("wifi")
		var verb string
		switch {
		case !hasVerb && hasWifi && isTruthy(wifi):
			verb = "Add"
		case !hasVerb:
			verb = "Replace"
		default:
			for _, known := range []string{"Add", "Replace", "Exec"} {
				if strings.EqualFold(known, jsjson.ToString(verbValue)) {
					verb = known
					break
				}
			}
		}
		if verb == "" {
			built.UnusableCommands = append(built.UnusableCommands, `"`+jsjson.ToString(verbValue)+`" is not a command a profile can carry.`)
			continue
		}

		if hasWifi && wifi.Kind == jsjson.Object {
			network, whyNot := wifiNetworkFrom(wifi)
			var wlanProfileXML string
			if whyNot == "" {
				wlanProfileXML, whyNot = buildWLANProfileXML(network)
			}
			if whyNot != "" {
				built.UnusableCommands = append(built.UnusableCommands, fmt.Sprintf("The Wi-Fi network %s could not be written: %s", stringifyField(wifi, "ssid"), whyNot))
				continue
			}
			scope := "Device"
			if scopeValue, _ := wifi.Get("scope"); scopeValue.Kind == jsjson.String && scopeValue.String == "User" {
				scope = "User"
			}
			ssid, _ := wifi.Get("ssid")
			// The instance is created by the Add of its WlanXml leaf, so it is always an Add.
			wlanData := jsjson.Value{Kind: jsjson.String, String: wlanProfileXML}
			items = append(items, windowsCommandItem{verb: "Add", locURI: fmt.Sprintf("./%s/Vendor/MSFT/WiFi/Profile/%s/WlanXml", scope, jstext.EncodeURIComponent(jsjson.ToString(ssid))), format: "chr", data: &wlanData})
			built.SettingsEnforced = append(built.SettingsEnforced, EnforcedSetting{Name: "WiFi/Profile/" + jsjson.ToString(ssid), Value: network.Security})
			// The EAP configuration is written here, so the model never sees that it names no server to trust.
			if strings.Contains(network.Security, "Enterprise") && !serverToTrust.MatchString(wlanProfileXML) {
				built.DeliveryNotes = append(built.DeliveryNotes, fmt.Sprintf("Add the RADIUS server names and root CA thumbprint for %s before deploying it, or users will be asked to trust the server's certificate when they first connect.", jsjson.ToString(ssid)))
			}
			continue
		}

		locURIValue, _ := command.Get("locURI")
		if locURIValue.Kind != jsjson.String || jstext.Trim(locURIValue.String) == "" {
			built.UnusableCommands = append(built.UnusableCommands, "A command had neither a LocURI nor a Wi-Fi network.")
			continue
		}
		locURI := jstext.Trim(locURIValue.String)
		// Exec runs a one-time command rather than setting a value.  Enrolling a SCEP certificate is the one Exec a
		// profile carries.
		if verb == "Exec" && !scepEnroll.MatchString(locURI) {
			built.UnusableCommands = append(built.UnusableCommands, locURI+" runs a one-time command, which a profile cannot do.")
			continue
		}
		node := reference.nodeAt(locURIValue.String)
		if node != nil && node.MustBeWrappedInAtomic {
			isAtomic = true
		}
		// Like its format, a user-only Policy node's scope comes from the reference: under ./Device it enforces
		// nothing, and Fleet rejects it.  A device-only node under ./User is left for Fleet to reject, since moving it
		// would apply it to every user without saying so.
		if node != nil && node.CSP == "Policy" && slices.Equal(node.Scopes, []string{"User"}) {
			locURI = policyVendorPrefix.ReplaceAllString(locURI, "./User/Vendor/")
		}
		var data *jsjson.Value
		if value, ok := command.Get("data"); ok && value.Kind != jsjson.Null {
			data = &value
		}
		formatValue, hasFormat := command.Get("format")
		givenFormat := "undefined"
		if hasFormat {
			givenFormat = strings.ToLower(jsjson.ToString(formatValue))
		}
		var format string
		switch {
		case node != nil:
			format = node.Format
		case ingestedADMXPolicy.MatchString(locURI):
			// An ingested ADMX template's policy, which the reference cannot list, always takes a policy fragment.
			format = "chr"
		case slices.Contains(syncMLFormats, givenFormat):
			format = givenFormat
		case syncMLFormatsByAlias[givenFormat] != "":
			format = syncMLFormatsByAlias[givenFormat]
		default:
			// A value's JSON type doesn't say which DFFormat the node declares, and a wrong <Format> deploys cleanly
			// and enforces nothing.
			built.UnusableCommands = append(built.UnusableCommands, locURI+" is not in the CSP reference and came with no recognized format, so its <Format> is unknown.")
			continue
		}
		if whyNot := whyDataDoesNotFit(data, format, verb); whyNot != "" {
			built.UnusableCommands = append(built.UnusableCommands, locURI+" "+whyNot)
			continue
		}
		items = append(items, windowsCommandItem{verb: verb, locURI: locURI, format: format, data: data})
		if data != nil {
			value := jsjson.ToString(*data)
			if format == "bool" || format == "int" {
				value = syncMLData(*data, format)
			}
			built.SettingsEnforced = append(built.SettingsEnforced, EnforcedSetting{Name: lastTwoSegments(locURI), Value: value})
		}
	}

	// The DeviceLock nodes that reset others go first, in that order, and every other command keeps its place.
	rank := func(item windowsCommandItem) int {
		if match := deviceLockNode.FindStringSubmatch(item.locURI); match != nil {
			if i := slices.Index(deviceLockNodesThatResetOthers, strings.ToLower(match[1])); i != -1 {
				return i
			}
		}
		return len(deviceLockNodesThatResetOthers)
	}
	sort.SliceStable(items, func(i, j int) bool { return rank(items[i]) < rank(items[j]) })

	rendered := make([]string, 0, len(items))
	for _, item := range items {
		lines := []string{"<" + item.verb + ">", "  <Item>"}
		if item.format != "null" {
			lines = append(lines, "    <Meta>", `      <Format xmlns="syncml:metinf">`+item.format+"</Format>", "    </Meta>")
		}
		lines = append(lines, "    <Target>", "      <LocURI>"+escapeXML(item.locURI)+"</LocURI>", "    </Target>")
		if item.data != nil {
			data := syncMLData(*item.data, item.format)
			// UserRights values are flat lists of accounts, never XML, and their &#xF000; separator only reaches Windows
			// as a character reference, which CDATA would keep as literal text.
			if userRightsNode.MatchString(item.locURI) {
				data = escapedSeparator.ReplaceAllString(escapeXML(withoutCDATAWrapper(jsjson.ToString(*item.data))), "&#xF000;")
			}
			lines = append(lines, "    <Data>"+data+"</Data>")
		}
		rendered = append(rendered, strings.Join(append(lines, "  </Item>", "</"+item.verb+">"), "\n"))
	}
	if isAtomic {
		for i := range rendered {
			rendered[i] = startOfLine.ReplaceAllString(rendered[i], "  ")
		}
		rendered = append(append([]string{"<Atomic>"}, rendered...), "</Atomic>")
	}
	built.Profile = strings.Join(rendered, "\n") + "\n"
	return built
}

// whyDataDoesNotFit is why a command's data can't be written for its node's format, as the rest of a sentence that
// starts with the node's LocURI, or empty when it can.
//
// An int node given true or false is refused rather than turned into a number: DeviceLock/DevicePasswordEnabled takes
// 0 for enabled, so no conversion is safe.
func whyDataDoesNotFit(data *jsjson.Value, format, verb string) string {
	if format == "node" {
		if data != nil {
			return "is an interior node, which holds other nodes rather than a value."
		}
		return ""
	}
	if data == nil {
		if verb == "Exec" || format == "null" {
			return ""
		}
		return "needs a value."
	}
	switch data.Kind {
	case jsjson.Array:
		return fmt.Sprintf("takes %s data, not a list.", format)
	case jsjson.Object:
		return fmt.Sprintf("takes %s data, not an object.", format)
	}
	text := jstext.Trim(jsjson.ToString(*data))
	if format == "int" && !wholeNumber.MatchString(text) {
		return "takes a whole number, not " + jsjson.Stringify(*data, "") + "."
	}
	if format == "bool" && !boolData.MatchString(text) {
		return "takes true or false, not " + jsjson.Stringify(*data, "") + "."
	}
	return ""
}

// syncMLData is the <Data> text for a value that fits its node's format.  A bool node given 0 or 1 is written false
// or true, which means the same thing.
func syncMLData(value jsjson.Value, format string) string {
	switch format {
	case "bool":
		return fmt.Sprint(trueData.MatchString(jstext.Trim(jsjson.ToString(value))))
	case "int":
		return jstext.Trim(jsjson.ToString(value))
	}
	// A model used to writing SyncML sometimes wraps a fragment in CDATA itself, and wrapping it again would break it.
	text := wrappedInCDATA.ReplaceAllString(jsjson.ToString(value), "${1}")
	if strings.ContainsAny(text, "<&") {
		return "<![CDATA[" + strings.ReplaceAll(text, "]]>", "]]]]><![CDATA[>") + "]]>"
	}
	// ]]> is the one sequence text outside a CDATA section may not contain.
	return strings.ReplaceAll(text, "]]>", "]]&gt;")
}

// lastTwoSegments is a LocURI's last two segments, which name the setting.
func lastTwoSegments(locURI string) string {
	segments := strings.Split(locURI, "/")
	return strings.Join(segments[max(len(segments)-2, 0):], "/")
}

// stringifyField is JSON.stringify of an object's field, which is "undefined" for a missing one.
func stringifyField(object jsjson.Value, key string) string {
	if value, ok := object.Get(key); ok {
		return jsjson.Stringify(value, "")
	}
	return "undefined"
}

// wifiNetworkFrom is the Wi-Fi network a command describes, or the reasons it doesn't describe one.  The reasons are
// the ones fleetdm.com's generator gives, which come from its framework's input validation.
func wifiNetworkFrom(wifi jsjson.Value) (wifiNetwork, string) {
	var problems []string
	stringInput := func(key string, required bool) string {
		value, ok := wifi.Get(key)
		if !ok {
			if required {
				problems = append(problems, `"`+key+`" is required, but it was not defined.`)
			}
			return ""
		}
		switch value.Kind {
		case jsjson.Null:
			problems = append(problems, `Invalid "`+key+"\":  Cannot use `null` for this required input.")
		case jsjson.Object:
			problems = append(problems, `Invalid "`+key+"\":\n  · Expecting a string, but got a dictionary.")
		case jsjson.Array:
			problems = append(problems, `Invalid "`+key+"\":\n  · Expecting a string, but got an array.")
		case jsjson.String:
			if value.String == "" && required {
				problems = append(problems, `Invalid "`+key+`":  Cannot use '' (empty string) for a required input.`)
			}
			return value.String
		default:
			return jsjson.ToString(value)
		}
		return ""
	}

	network := wifiNetwork{ConnectAutomatically: true}
	network.SSID = stringInput("ssid", true)
	problemsBeforeSecurity := len(problems)
	network.Security = stringInput("security", true)
	if len(problems) == problemsBeforeSecurity && !slices.Contains(wlanSecurities, network.Security) {
		problems = append(problems, fmt.Sprintf("Invalid \"security\":\n  · Value (%s) was not in the configured whitelist (%s)", jstext.Inspect(network.Security), strings.Join(wlanSecurities, ", ")))
	}
	// A falsy passphrase is no passphrase.
	if passphrase, ok := wifi.Get("passphrase"); ok && isTruthy(passphrase) {
		network.Passphrase = stringInput("passphrase", false)
	}
	if eap, ok := wifi.Get("eap"); ok && eap.Kind == jsjson.Object {
		network.EAP = &eap
	}
	if hidden, ok := wifi.Get("hidden"); ok && hidden.Kind == jsjson.Bool && hidden.Bool {
		network.Hidden = true
	}
	if connect, ok := wifi.Get("connectAutomatically"); ok && connect.Kind == jsjson.Bool && !connect.Bool {
		network.ConnectAutomatically = false
	}
	return network, strings.Join(problems, "; ")
}
