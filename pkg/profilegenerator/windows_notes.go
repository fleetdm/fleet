package profilegenerator

import (
	"fmt"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/schema"
)

// AdditionalProfile is a profile to upload alongside the generated one.
type AdditionalProfile struct {
	Filename string `json:"filename"`
	Profile  string `json:"profile"`
}

var (
	cspItem                 = jstext.MustCompileRegexp(`<Item\b[^>]*>[\s\S]*?</Item\s*>`)
	cspItemLocURI           = jstext.MustCompileRegexp(`<LocURI\b[^>]*>\s*([\s\S]*?)\s*</LocURI\s*>`)
	cspItemData             = jstext.MustCompileRegexp(`<Data\b[^>]*>([\s\S]*?)</Data\s*>`)
	anyCDATASection         = jstext.MustCompileRegexp(`<!\[CDATA\[[\s\S]*?\]\]>`)
	cdataWrapped            = jstext.MustCompileRegexp(`^\s*<!\[CDATA\[([\s\S]*)\]\]>\s*$`)
	removeWindowsStore      = jstext.MustCompileRegexp(`(?i)/ADMX_WindowsStore/RemoveWindowsStore_[12]$`)
	enabledFragment         = jstext.MustCompileRegexp(`(?i)<enabled\s*/>`)
	disabledFragment        = jstext.MustCompileRegexp(`(?i)<disabled\s*/>`)
	managementPlaneLocURI   = jstext.MustCompileRegexp(`(?i)<LocURI\b[^>]*>[^<]*?(?:/MSFT|\./SyncML)/(AppLocker|DMClient|DMAcc|EnrollmentStatusTracking)\b`)
	plainItem               = jstext.MustCompileRegexp(`<Item>[\s\S]*?</Item>`)
	plainItemLocURI         = jstext.MustCompileRegexp(`<LocURI>\s*([\s\S]*?)\s*</LocURI>`)
	plainItemData           = jstext.MustCompileRegexp(`<Data>([\s\S]*?)</Data>`)
	deviceLockLocURIEnd     = jstext.MustCompileRegexp(`(?i)/Policy/Config/DeviceLock/([^/<\s]+)\s*</LocURI>`)
	namesAPIN               = jstext.MustCompileRegexp(`(?i)\bPINs?\b`)
	passportForWorkTenantID = jstext.MustCompileRegexp(`(?i)/Vendor/MSFT/PassportForWork/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/`)
	wallpaperLock           = jstext.MustCompileRegexp(`(?i)/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_NoDesktopBackgroundUI$`)
	wallpaperImage          = jstext.MustCompileRegexp(`(?i)/Policy/Config/ADMX_Desktop/Wallpaper$`)
	desktopImageURL         = jstext.MustCompileRegexp(`(?i)/Personalization/DesktopImageUrl$`)
	notBlank                = jstext.MustCompileRegexp(`\S`)
)

// joinNotes is the non-empty notes, joined into one paragraph.
func joinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(note string) bool { return note == "" }), " ")
}

// firstSubmatch is a regular expression's first capture in text, or empty.
func firstSubmatch(pattern interface{ FindStringSubmatch(string) []string }, text string) string {
	if match := pattern.FindStringSubmatch(text); match != nil {
		return match[1]
	}
	return ""
}

// withoutCDATAWrapper is an element's text without a CDATA section wrapping all of it.
func withoutCDATAWrapper(text string) string {
	return cdataWrapped.ReplaceAllString(text, "${1}")
}

// windowsCSPItCannotWrite is why a Windows profile can't be delivered because it writes to a CSP it mustn't, or empty.
//
// The reference leaves these CSPs out and the prompt refuses them, but a model can still write one from memory.  Read
// outside CDATA, where a value such as a sign-in message can quote a LocURI.
func windowsCSPItCannotWrite(profile string) string {
	csp := firstSubmatch(managementPlaneLocURI, anyCDATASection.ReplaceAllString(profile, "<![CDATA[]]>"))
	switch {
	case csp == "":
		return ""
	case strings.EqualFold(csp, "AppLocker"):
		return "AppLocker rules can't be generated here. Windows merges them with every other AppLocker policy on the device, so they can block apps the request didn't name or undo an allow-list the device already has."
	}
	return fmt.Sprintf("The %s CSP can't be written here. The MDM uses it to manage the device, and a profile that changes it can cut the device off.", csp)
}

// notesOnWindowsNodesThatMayDoNothing is notes on the nodes a Windows profile sets that deploy cleanly and may still
// do nothing, which nothing else in the profile says: a node Microsoft deprecated, and the Store policy, which Windows
// Pro ignores.
//
// Read from the profile rather than from the commands, so a profile the model wrote itself gets them too.
func notesOnWindowsNodesThatMayDoNothing(reference *windowsReference, profile string) []string {
	type itemSet struct{ locURI, data string }
	var items []itemSet
	for _, item := range cspItem.FindAllString(profile, -1) {
		data := withoutCDATAWrapper(firstSubmatch(cspItemData, item))
		items = append(items, itemSet{
			locURI: firstSubmatch(cspItemLocURI, item),
			data:   strings.ReplaceAll(strings.ReplaceAll(data, "&lt;", "<"), "&gt;", ">"),
		})
	}

	var notes []string
	var deprecatedNodeNames []string
	for _, item := range items {
		if name := lastTwoSegments(item.locURI); reference.isDeprecated(item.locURI) && !slices.Contains(deprecatedNodeNames, name) {
			deprecatedNodeNames = append(deprecatedNodeNames, name)
		}
	}
	switch len(deprecatedNodeNames) {
	case 0:
	case 1:
		notes = append(notes, fmt.Sprintf("Microsoft has deprecated %s, so it may have no effect on current versions of Windows.", deprecatedNodeNames[0]))
	default:
		listedNames := strings.Join(deprecatedNodeNames, " and ")
		if len(deprecatedNodeNames) > 2 {
			last := len(deprecatedNodeNames) - 1
			listedNames = strings.Join(deprecatedNodeNames[:last], ", ") + ", and " + deprecatedNodeNames[last]
		}
		notes = append(notes, fmt.Sprintf("Microsoft has deprecated %s, so they may have no effect on current versions of Windows.", listedNames))
	}
	// Microsoft's editions table leaves Pro out, and the reference does not carry editions.
	if slices.ContainsFunc(items, func(item itemSet) bool {
		return removeWindowsStore.MatchString(item.locURI) && enabledFragment.MatchString(item.data)
	}) {
		notes = append(notes, "Turning off the Microsoft Store works only on Windows Enterprise, Education, and IoT Enterprise. On Windows Pro, the Store stays available, and blocking it there takes an AppLocker rule.")
	}
	return notes
}

// Fleet's limit on a profile's content.  Its MaxProfileSize is 1.5MiB, but the extra half is headroom for base64
// encoding, and the upload error reports 1 MB.
const maxProfileBytes = 1000 * 1000

var (
	// One command, which can't be matched with a backreference to its verb in Go.
	syncMLCommand      = jstext.MustCompileRegexp(`[ \t]*(?:<Add\b[^>]*>[\s\S]*?</Add>|<Replace\b[^>]*>[\s\S]*?</Replace>|<Exec\b[^>]*>[\s\S]*?</Exec>)[ \t]*\n?`)
	admxInstallPath    = jstext.MustCompileRegexp(`(?i)ConfigOperations/ADMXInstall`)
	ingestedPolicyArea = jstext.MustCompileRegexp(`(?i)^\./(?:Device|User)/Vendor/MSFT/Policy/Config/([^/~]+)~Policy~`)
	admxDataID         = jstext.MustCompileRegexp(`(?i)<data\s+id="([^"]+)"`)
	atomicOpening      = jstext.MustCompileRegexp(`^\s*<Atomic\b[^>]*>\s*`)
	leadingSpace       = jstext.MustCompileRegexp(`^\s+`)
)

// withADMXInstalls is a Windows profile with the ADMX templates its third-party policies need installed.
type withADMXInstalls struct {
	Profile string
	// ADMXInstallProfiles is set when the templates are too large to share a file with the policies.
	ADMXInstallProfiles []AdditionalProfile
	DeliveryNotes       []string
}

// addADMXInstallCommands adds the ADMXInstall command for every third-party ADMX template a Windows profile uses.
//
// A third-party app's policy (GoogleChrome~Policy~googlechrome~Startup/HomepageLocation) only exists on a device once
// the app's ADMX template has been ingested, so the profile has to carry the template too.  The model can't write it
// -- chrome.admx alone is ~450KB -- so the generator tells it not to, and this adds it, ahead of the policies that need
// it.
func addADMXInstallCommands(reference *windowsReference, profile string) (withADMXInstalls, error) {
	templatesByID := map[string]admxTemplate{}
	templateIDsByAppName := map[string]string{}
	for _, template := range reference.admxTemplates {
		templatesByID[template.ID] = template
		templateIDsByAppName[strings.ToLower(template.AppName)] = template.ID
	}
	nodesByLowercaseLocURI := map[string]*cspNode{}
	for i := range reference.admxNodes {
		node := &reference.admxNodes[i]
		for _, scope := range node.Scopes {
			nodesByLowercaseLocURI[strings.ToLower(fmt.Sprintf("./%s/Vendor/MSFT/Policy/Config/%s/%s", scope, node.Area, node.Name))] = node
		}
	}

	// Anything the model wrote at an ADMXInstall path is dropped.  It is told not to, but still sometimes tries, and
	// what it produces is a truncated or invented template.
	profileWithoutInstalls := syncMLCommand.ReplaceAllStringFunc(profile, func(command string) string {
		if admxInstallPath.MatchString(command) {
			return ""
		}
		return command
	})

	var templateIDsUsed, unknownPolicies, unknownDataIDs []string
	// Each command is read item by item, since one <Add> or <Replace> can carry several <Item>s.  A command whose
	// LocURI sits outside any <Item> -- the model sometimes puts <Target> beside its <Item> -- is read whole, since a
	// policy missed here is a profile shipped without the template it needs.
	for _, command := range syncMLCommand.FindAllString(profileWithoutInstalls, -1) {
		segments := slices.DeleteFunc(plainItem.FindAllString(command, -1), func(item string) bool { return !strings.Contains(item, "<LocURI>") })
		if len(segments) == 0 {
			segments = []string{command}
		}
		for _, segment := range segments {
			locURI := jstext.Trim(firstSubmatch(plainItemLocURI, segment))
			area := firstSubmatch(ingestedPolicyArea, locURI)
			if area == "" {
				continue
			}
			node := nodesByLowercaseLocURI[strings.ToLower(locURI)]
			if node == nil {
				unknownPolicies = append(unknownPolicies, locURI)
				// Still installed when the app is recognized: a policy name that is slightly off fails on its own,
				// while a missing template takes every other policy in the profile down with it.
				if templateID := templateIDsByAppName[strings.ToLower(area)]; templateID != "" {
					templateIDsUsed = append(templateIDsUsed, templateID)
				}
				continue
			}
			templateIDsUsed = append(templateIDsUsed, node.ADMXTemplate)
			for _, dataID := range admxDataID.FindAllStringSubmatch(segment, -1) {
				if !slices.ContainsFunc(node.ADMXElements, func(element admxElement) bool { return element.ID == dataID[1] }) {
					unknownDataIDs = append(unknownDataIDs, node.Name+": "+dataID[1])
				}
			}
		}
	}

	var templatesToInstall []admxTemplate
	for _, id := range templateIDsUsed {
		if !slices.ContainsFunc(templatesToInstall, func(template admxTemplate) bool { return template.ID == id }) {
			templatesToInstall = append(templatesToInstall, templatesByID[id])
		}
	}

	// What the admin needs to know that the profile does not show.
	deliveryNotesFor := func(installProfiles []AdditionalProfile) []string {
		var notes []string
		names := make([]string, 0, len(templatesToInstall))
		for _, template := range templatesToInstall {
			names = append(names, fmt.Sprintf("%s (%s)", template.DisplayName, template.VendorVersion))
		}
		templateNames := strings.Join(names, ", ")
		switch {
		case installProfiles != nil:
			filenames := make([]string, 0, len(installProfiles))
			for _, installProfile := range installProfiles {
				filenames = append(filenames, installProfile.Filename)
			}
			notes = append(notes, fmt.Sprintf("The ADMX templates these policies need -- %s -- are too large to share a file with them, so each is in its own profile (%s); upload those too, and expect these policies to fail on a host until its template profile has been delivered.", templateNames, strings.Join(filenames, ", ")))
		case len(templatesToInstall) == 1:
			notes = append(notes, fmt.Sprintf("The ADMX template these policies need -- %s -- is installed at the top of this profile; if another profile installs a different version, whichever is delivered last wins.", templateNames))
		case len(templatesToInstall) > 1:
			notes = append(notes, fmt.Sprintf("The ADMX templates these policies need -- %s -- are installed at the top of this profile; if another profile installs a different version, whichever is delivered last wins.", templateNames))
		}
		// A third-party policy or <data> id that isn't in its template, which the device will reject.
		switch len(unknownPolicies) {
		case 0:
		case 1:
			notes = append(notes, fmt.Sprintf("Check %s: it is not in the vendor's ADMX template, so the device will reject it.", unknownPolicies[0]))
		default:
			notes = append(notes, fmt.Sprintf("Check %s: they are not in the vendor's ADMX template, so the device will reject them.", strings.Join(unknownPolicies, ", ")))
		}
		switch len(unknownDataIDs) {
		case 0:
		case 1:
			notes = append(notes, fmt.Sprintf("Check the <data> id %s: not in the vendor's ADMX template.", unknownDataIDs[0]))
		default:
			notes = append(notes, fmt.Sprintf("Check the <data> ids %s: not in the vendor's ADMX template.", strings.Join(unknownDataIDs, ", ")))
		}
		return notes
	}

	if len(templatesToInstall) == 0 {
		return withADMXInstalls{Profile: profileWithoutInstalls, DeliveryNotes: deliveryNotesFor(nil)}, nil
	}

	// Shaped exactly like the install command in Fleet's tested ADMX profiles (docs/solutions/windows/
	// configuration-profiles/): a <Replace>, and the template's <?xml ...?> declaration directly after <![CDATA[, since
	// a line break between the two made ADMXInstall fail with status 500.
	installCommands := make([]string, 0, len(templatesToInstall))
	for _, template := range templatesToInstall {
		admx, err := schema.ADMXTemplate(template.Path)
		if err != nil {
			return withADMXInstalls{}, fmt.Errorf("reading the %s ADMX template: %w", template.ID, err)
		}
		installCommands = append(installCommands, strings.Join([]string{
			"<Replace>",
			"  <Item>",
			"    <Meta>",
			`      <Format xmlns="syncml:metinf">chr</Format>`,
			"    </Meta>",
			"    <Target>",
			"      <LocURI>" + template.InstallLocURI + "</LocURI>",
			"    </Target>",
			"    <Data><![CDATA[" + leadingSpace.ReplaceAllString(string(admx), "") + "]]></Data>",
			"  </Item>",
			"</Replace>",
		}, "\n"))
	}

	// Fleet requires an <Atomic> to be the profile's only top-level command, so in a profile wrapped in one the
	// installs go inside it, ahead of the policies.
	var combined string
	if opening := atomicOpening.FindString(profileWithoutInstalls); opening != "" {
		combined = opening + strings.Join(installCommands, "\n") + "\n" + profileWithoutInstalls[len(opening):]
	} else {
		combined = strings.Join(installCommands, "\n") + "\n" + leadingSpace.ReplaceAllString(profileWithoutInstalls, "")
	}
	if len(combined) <= maxProfileBytes {
		return withADMXInstalls{Profile: combined, DeliveryNotes: deliveryNotesFor(nil)}, nil
	}

	// Too large for Fleet, so each template's install command is a profile of its own.
	installProfiles := make([]AdditionalProfile, 0, len(templatesToInstall))
	for i, template := range templatesToInstall {
		installProfiles = append(installProfiles, AdditionalProfile{
			Filename: "install-" + template.ID + "-admx-template.xml",
			Profile:  installCommands[i] + "\n",
		})
	}
	return withADMXInstalls{Profile: profileWithoutInstalls, ADMXInstallProfiles: installProfiles, DeliveryNotes: deliveryNotesFor(installProfiles)}, nil
}

var (
	chromeStartupPolicy = jstext.MustCompileRegexp(`(?i)/GoogleChrome~Policy~googlechrome(_recommended)?~Startup(?:_recommended)?/([^/]+?)(?:_recommended)?$`)
	restoreOnStartup    = jstext.MustCompileRegexp(`(?i)<data\s+id="RestoreOnStartup"\s+value="(\d+)"`)
	mentionsNewTabPage  = jstext.MustCompileRegexp(`(?i)HomepageIsNewTabPage`)
)

// withChromeHomepageNote is the delivery notes, with a note added when the profile sets Chrome's homepage URL without
// what makes it take effect.
//
// Chrome ignores HomepageLocation while the homepage is the New Tab page, which is its default, and the homepage is
// only opened by the Home button, which is hidden by default.  A request to "set the Chrome homepage" usually gets
// HomepageLocation alone, which is delivered and shows in chrome://policy but changes nothing the user sees.
func withChromeHomepageNote(profile, deliveryNotes string) string {
	// The Data of each Chrome Startup policy the profile sets, by policy name.  A mandatory policy wins over its
	// recommended twin.
	mandatory, recommended := map[string]string{}, map[string]string{}
	for _, item := range plainItem.FindAllString(profile, -1) {
		locURI := jstext.Trim(firstSubmatch(plainItemLocURI, item))
		if match := chromeStartupPolicy.FindStringSubmatch(locURI); match != nil {
			level := mandatory
			if match[1] != "" {
				level = recommended
			}
			level[strings.ToLower(match[2])] = firstSubmatch(plainItemData, item)
		}
	}
	dataOf := func(name string) string {
		if data, ok := mandatory[name]; ok {
			return data
		}
		return recommended[name]
	}
	isEnabled := func(name string) bool { return enabledFragment.MatchString(dataOf(name)) }
	isDisabled := func(name string) bool { return disabledFragment.MatchString(dataOf(name)) }

	if !isEnabled("homepagelocation") {
		return deliveryNotes
	}
	// Startup opens specific pages only in modes 4 and 6, and only the ones in RestoreOnStartupURLs.
	startupMode := firstSubmatch(restoreOnStartup, dataOf("restoreonstartup"))
	opensPagesOnStartup := isEnabled("restoreonstartup") && (startupMode == "4" || startupMode == "6") && isEnabled("restoreonstartupurls")

	var notes []string
	if !isDisabled("homepageisnewtabpage") && !mentionsNewTabPage.MatchString(deliveryNotes) {
		notes = append(notes, "Chrome ignores HomepageLocation while the homepage is the New Tab page, which is its default, so disable HomepageIsNewTabPage too.")
	}
	var missing []string
	if !isEnabled("showhomebutton") {
		missing = append(missing, "enable ShowHomeButton to show the Home button")
	}
	if !opensPagesOnStartup {
		missing = append(missing, "set RestoreOnStartup to 4 (Open a list of URLs) and RestoreOnStartupURLs to open the page when Chrome starts")
	}
	if len(missing) > 0 {
		notes = append(notes, "The homepage only opens from the Home button, which is hidden by default: "+strings.Join(missing, ", and ")+".")
	}
	if len(notes) == 0 {
		return deliveryNotes
	}
	return joinNotes(append([]string{deliveryNotes}, notes...)...)
}

// The DeviceLock area holds two sets of password nodes under lookalike names, and nothing in the profile tells the
// admin which one they got or that the other exists.
var (
	accountPasswordPolicyNodes = []string{"minimumpasswordlength", "passwordcomplexity", "passwordhistorysize", "maximumpasswordage", "minimumpasswordage"}
	// Only the device lock nodes that have an account policy lookalike.  DevicePasswordEnabled, the idle lock and the
	// failed-attempt limit have none, so a profile of those alone leaves the admin nothing to choose between.
	deviceLockPasswordNodes = []string{"mindevicepasswordlength", "mindevicepasswordcomplexcharacters", "alphanumericdevicepasswordrequired", "devicepasswordhistory", "devicepasswordexpiration"}
)

//nolint:gosec // Notes about password settings, not credentials.
const (
	accountPasswordPolicyReach = "apply only on Windows 11, version 22H2 or 23H2 with KB5053657, and version 24H2 and later"
	deviceLockPasswordEffect   = "apply to a PIN as well as a password, and applying them makes every local account change its password at next sign-in"
)

// windowsPasswordPolicyNote says which of the DeviceLock area's two sets of password nodes a profile used, or is
// empty.
func windowsPasswordPolicyNote(profile, instructions string) string {
	var nodesSet []string
	for _, match := range deviceLockLocURIEnd.FindAllStringSubmatch(profile, -1) {
		nodesSet = append(nodesSet, strings.ToLower(match[1]))
	}
	setsAny := func(nodes []string) bool {
		return slices.ContainsFunc(nodesSet, func(node string) bool { return slices.Contains(nodes, node) })
	}
	setsAccountPasswordPolicy, setsDeviceLockPassword := setsAny(accountPasswordPolicyNodes), setsAny(deviceLockPasswordNodes)
	switch {
	case setsAccountPasswordPolicy && setsDeviceLockPassword:
		return fmt.Sprintf("This profile sets both Windows' password policy for user accounts and the device lock's password settings. The account settings %s. The device lock settings %s.", accountPasswordPolicyReach, deviceLockPasswordEffect)
	case setsAccountPasswordPolicy:
		return fmt.Sprintf("These are Windows' password policy settings for user accounts, which %s. To cover Windows 10 or set rules for a PIN, ask for the device lock's password settings instead.", accountPasswordPolicyReach)
	case setsDeviceLockPassword && namesAPIN.MatchString(instructions):
		// A PIN asked for without a tenant ID gets the device lock, and nothing else tells the admin the Windows Hello
		// for Business rules exist.  Which of the two wins isn't stated: Microsoft's PassportForWork CSP page says its
		// values take precedence, and its Windows Hello for Business configuration page says the strictest applies.
		return fmt.Sprintf("These are the device lock's password settings, which %s. For a Windows Hello for Business PIN policy on devices joined to Microsoft Entra, ask again with your Entra tenant ID.", deviceLockPasswordEffect)
	case setsDeviceLockPassword:
		return fmt.Sprintf("These are the device lock's password settings, which %s. To set the password policy for user accounts instead, ask for an account password policy.", deviceLockPasswordEffect)
	}
	return ""
}

// windowsHelloTenantNote says a PassportForWork profile does nothing on a device outside the tenant it names, or is
// empty.
func windowsHelloTenantNote(profile string) string {
	var tenantIDs []string
	for _, match := range passportForWorkTenantID.FindAllStringSubmatch(profile, -1) {
		if id := strings.ToLower(match[1]); !slices.Contains(tenantIDs, id) {
			tenantIDs = append(tenantIDs, id)
		}
	}
	if len(tenantIDs) == 0 {
		return ""
	}
	return fmt.Sprintf("These Windows Hello for Business settings apply only to devices joined to the Microsoft Entra tenant %s, so scope this profile to those devices.", strings.Join(tenantIDs, " or "))
}

// wallpaperNote says the wallpaper lock needs an image too, or is empty.
//
// Microsoft documents that the wallpaper lock only holds once an image is set too, and a request to lock the wallpaper
// rarely names one, so the lock is generated alone and the admin is told what it still needs.
func wallpaperNote(profile string) string {
	items := plainItem.FindAllString(profile, -1)
	setsNode := func(locURIPattern, dataPattern interface{ MatchString(string) bool }) bool {
		return slices.ContainsFunc(items, func(item string) bool {
			return locURIPattern.MatchString(firstSubmatch(plainItemLocURI, item)) && dataPattern.MatchString(withoutCDATAWrapper(firstSubmatch(plainItemData, item)))
		})
	}
	if setsNode(wallpaperLock, enabledFragment) && !setsNode(wallpaperImage, enabledFragment) && !setsNode(desktopImageURL, notBlank) {
		return "Users can still change the wallpaper until an image is set too: enable ADMX_Desktop/Wallpaper with the path of a .bmp or .jpg already on each host, or, on Windows Enterprise and Education, set Personalization/DesktopImageUrl to an https URL."
	}
	return ""
}
