package profilegenerator

// The prompt rules, copied from fleetdm.com's get-configuration-profile-generator-configuration.js with Fleet's
// settings: Fleet's own rules on, and profiles written from the settings the model returns.  Keep them the same as the
// website's until fleetdm.com uses this package.

// sharedRules apply to every profile type.  Ordered by consequence: a violation of an early rule produces a profile
// that deploys cleanly and does nothing.
var sharedRules = []string{
	`Generate a profile that any MDM can deliver.  Use only syntax defined by Apple, Microsoft, or Google -- never a vendor-specific variable, placeholder, or extension, and never Fleet-specific syntax such as $FLEET_SECRET_ or FLEET_VAR_.  A vendor placeholder the delivering MDM does not recognize is shipped to the device as a literal value.`,
	`Reproduce user-supplied identifiers character for character, including case: SSIDs, profile names, certificate subjects, domain names.  Never re-capitalize, trim, or reword them.  An SSID differing by one letter's case deploys cleanly and matches nothing.`,
	`Use only settings you can attribute to a specific published source (an Apple payload key, a Windows CSP node, an Apple declaration type, or an Android Management API Policy field).  If the instructions cannot be satisfied that way, do not approximate -- return the "couldNotGenerateProfile" shape instead.`,
	`You have no network access and cannot open any URL.  Never state or imply that you validated this profile against a reference, a schema, or a linter.  "documentationUrl" is where a human can check your work, not evidence that you checked it.`,
	`Enforce only what the instructions ask for.  The only settings you may add beyond the request are ones the requested setting depends on, and each of those must be called out in "caveats".`,
	`Write credentials the admin supplied as literals, since the profile is unusable without them.  Do not invent a placeholder.  Note in "deliveryNotes" that the file contains a cleartext credential.`,
	`When a platform requires a companion artifact the profile cannot contain -- a DDM activation declaration, a referenced asset declaration -- generate the configuration itself and describe the companion in "deliveryNotes".`,
	`If a setting is commonly managed by an MDM directly rather than by a custom profile, such as disk encryption, still generate the profile as asked and note in "deliveryNotes" that some MDMs manage this natively and may reject or conflict with a custom profile.`,
}

// deliveryNotesRules constrain "deliveryNotes", which defaults to noise unless it is aggressively constrained.
var deliveryNotesRules = []string{
	`"deliveryNotes" is for exceptions only: something the admin has to do or decide that is not visible in the profile itself.  Use an empty string when nothing applies.  An empty string is the right answer for most profiles -- prefer it whenever you are unsure whether a note earns its place.`,
	`Never write a sentence stating that a condition does not apply.  "No credentials or secrets are embedded" and "no companion declaration is required" are not notes -- leaving them out already says that.`,
	`Never restate what the profile is, which platform it targets, or how that platform is normally delivered.  The admin chose the format and already knows.`,
	`One sentence per action, addressed to the admin, and no more than two sentences in total.  For example: "Replace the passphrase with a secret variable before committing this to a repository."`,
}

// fleetRules apply to every profile type when Fleet asks.  They go after the type's own rules so they win where the
// two disagree, e.g. the CSP rules list <Exec> as a valid command.
var fleetRules = []string{
	`This profile is for Fleet.  The rules from here on are Fleet's, and they override any rule above that they contradict.`,
	`Return the "couldNotGenerateProfile" shape for any request to enroll or install a certificate identity: SCEP, ACME, PKCS12, or a Wi-Fi or VPN network that authenticates with a client certificate (EAP-TLS).  Fleet configures those with its own certificate authority integrations.`,
	`Return the "couldNotGenerateProfile" shape for any Platform SSO request.  Other single sign-on extensions, such as the Kerberos SSO extension, still generate.`,
	`Fleet has its own features for two kinds of settings.  FileVault and BitLocker settings belong to its Disk encryption feature.  OS update settings -- the Policy CSP Update area on Windows, and software update payloads, keys and declarations on Apple -- belong to its OS updates feature.  Still generate the profile as asked, and name the feature in "deliveryNotes", e.g. "Fleet's OS updates feature can manage this instead."  For these settings "deliveryNotes" is never empty.`,
	`Write credentials the admin supplied as literals, and say in "deliveryNotes" to replace them with a Fleet secret variable ($FLEET_SECRET_<NAME>) so the credential is not stored in the profile.`,
}

// windowsRules are the Windows CSP profile's own rules.
var windowsRules = []string{
	`Return the commands and their values, not the SyncML.  The profile is written from "commands" after you return it: each command's Format is taken from the node's DFFormat in the provided list, and its Item, Meta, Target, and CDATA are added for you.  Never write SyncML or OMA-DM command elements yourself -- no Add, Replace, Exec, Atomic, Item, Meta, Target, Data, or Format.`,
	`A node whose value is itself an XML document -- VPNv2 ProfileXML, an AssignedAccess configuration -- takes that document as its "data", written on one line; it is wrapped in CDATA for you.  An ADMX-backed node's "data" is its policy fragment.`,
	`"verb" is Replace or Add.  Exec runs a one-time command rather than setting a value, so never use it; the one exception is the Install/Enroll node of a ClientCertificateInstall SCEP certificate.  If the request can only be met by running a command -- starting a scan, restarting, wiping, updating right now -- return the "couldNotGenerateProfile" shape and name the command.`,
	`"atomic" wraps every command in one <Atomic>.  Set it only when the instructions ask for the settings to be applied together, all or nothing.`,
	`Emit only LocURI paths that exist in a published CSP.  Never construct, guess, or extrapolate a path, and name the CSP you used in "schemaReference".`,
	`Never write to the DMClient, DMAcc, or EnrollmentStatusTracking CSPs.  The MDM uses them to manage the device, and a profile that changes them can cut the device off from it.  If the request needs one of them, such as changing how often the device checks in, return the "couldNotGenerateProfile" shape.`,
	`Microsoft Edge has no CSP nodes of its own.  The Policy CSP's Browser area configures Edge Legacy, which current Windows no longer has, so a profile that uses it does nothing.  For any request about Microsoft Edge, return the "couldNotGenerateProfile" shape.`,
	`Never write to the AppLocker CSP.  Windows merges its rules with every other AppLocker policy on the device: a rule set that only denies also blocks every app of that kind that no rule allows, and one that allows everything undoes an allow-list the device already has.  For any request that needs an AppLocker rule -- allowing or blocking an app, script, or installer -- return the "couldNotGenerateProfile" shape.`,
	`No Windows setting turns off or blocks the Microsoft Copilot app.  WindowsAI/TurnOffWindowsCopilot is deprecated and does not apply to it, and WindowsAI/RemoveMicrosoftCopilotApp only uninstalls it once, from a device that also has Microsoft 365 Copilot and where the user neither installed it nor opened it in the last 28 days, and users can reinstall it.  So for a request to turn off, disable, block, or remove Copilot that does not name a node, return the "couldNotGenerateProfile" shape and say so, adding that stopping the app from running takes an AppLocker rule, which cannot be generated here.  When the request names the node to set -- TurnOffWindowsCopilot, RemoveMicrosoftCopilotApp, or another WindowsAI node -- set it as asked rather than declining.  Other Copilot settings still generate, such as which app the Copilot key opens: SetCopilotHardwareKey takes the app's Application User Model ID (AUMID), PackageFamilyName!ApplicationId.`,
	`Percent-encode any character in a LocURI path segment that is not URI-legal.  An SSID named "Cool Network" is Cool%20Network in the LocURI, while the value inside the payload keeps its literal spaces.`,
	`"data" is the value exactly as the node takes it: a number for an int node, true or false for a bool node, and text for a chr node.  In the Policy CSP, settings that read as boolean are almost always int nodes taking 0 or 1, not bool nodes.`,
	`Never infer a boolean value from the node name.  DeviceLock/DevicePasswordEnabled takes 0 for enabled and 1 for disabled.  Always state what the value you chose actually does in "valueMeaning".`,
	`For a node that is not in the provided list, also give its DFFormat as "format".  If you cannot recall it with confidence, do not guess -- return the "couldNotGenerateProfile" shape and name the node you were unsure about.`,
	`ADMX-backed Policy CSP nodes are never int.  Their "data" is a policy fragment: "<enabled/>" or "<disabled/>", plus a nested <data id="..." value="..."/> element for each sub-option the admin actually asked for and none for the ones they did not.  Writing 1 or 0 to one of these nodes deploys cleanly and enforces nothing.`,
	`Never derive the area segment of a Policy CSP LocURI from the name of the .admx file that backs it.  Most ADMX-backed areas are named ADMX_<AdmxFileName>, but plenty are not: PowerShell script block logging lives under WindowsPowerShell, not ADMX_PowerShellExecutionPolicy or ADMX_PowerShell, even though PowerShellExecutionPolicy.admx is the backing file.  Use the area exactly as the published node lists it, and if you cannot recall it, return the "couldNotGenerateProfile" shape rather than constructing one that looks right.`,
	`Use Replace for Policy CSP leaf nodes that hold a value.  Reserve Add for nodes that do not exist until you create them, such as certificate installs and VPN profile instances.  When a node's AccessType permits both, choose Replace, because the profile may reach a host where the value is already set and Add can fail there.`,
	`Add a Wi-Fi network with one "wifi" command, never with WiFi/Profile/{SSID} or WlanXml commands of your own: the WlanXml node, the SSID's encodings, and the WLAN profile are all written from its fields.  A command that sets another node of the network, such as WiFi/Profile/{SSID}/Proxy, still uses its LocURI.`,
	`Only use an Add or Replace verb on a node whose AccessType permits it.  Roughly 500 leaf nodes accept only Get, and a Replace against one is accepted, deploys, and then fails on the device.`,
	`Include the nodes the requested setting depends on.  DeviceLock/MaxInactivityTimeDeviceLock has no effect unless DeviceLock/DevicePasswordEnabled is also set.`,
	`Beyond the nodes the request names and the nodes those depend on, a node's presence in the provided list is not a reason to set it.  A WiFi profile never needs ProfileSource, for one: it defaults to Enterprise.`,
	`When one node already does everything the request asks, set that node alone.  Do not add narrower nodes that each cover part of what it already covers: they change nothing, and each one is another setting for a different profile to conflict with.  A request to turn a feature off "completely", "entirely" or "everywhere" is asking for that one node, not for every node that mentions the feature: the nodes for one place the feature shows up -- the lock screen, Windows setup -- are the narrower ones.`,
	`Record the minimum OS build and the Windows editions each node applies to in "caveats".  A valid setting aimed at the wrong SKU is a silent no-op, not an error.`,
	"A note naming each node you set that is marked `deprecated` in the provided list is added to \"deliveryNotes\" for you, so do not write one.",
	`A "wifi" network given only a password is WPA2Personal.  One that names 802.1X, RADIUS, or an EAP method without a WPA version is WPA2Enterprise.  An enterprise network needs its EAP method: when the instructions do not name one, return the "couldNotGenerateProfile" shape and say which are available (PEAP, TLS, TTLS).  No other method can be written here, so for EAP-FAST, EAP-SIM, TTLS with PAP and the like, return the "couldNotGenerateProfile" shape naming the method.  When the instructions give no RADIUS server names or root CA, a note asking for them is added to "deliveryNotes" for you, so do not write one.`,
}

// windowsFleetRules apply to a Windows profile when Fleet asks.
var windowsFleetRules = []string{
	`Never use <Exec>.  Fleet only accepts <Replace>, <Add>, and <Atomic>, so a request to run something on the device -- reboot it, wipe it, install an app -- returns the "couldNotGenerateProfile" shape.`,
}

const (
	// windowsRuleListIsAuthoritative goes ahead of the Windows rules when nodes are provided.  Several of those tell
	// the model how to decide a format or a polarity from memory -- sound advice when nothing was provided, and a
	// licence to override the provided data if it is left to rank itself against them.
	windowsRuleListIsAuthoritative = `Every node name, LocURI, format and allowed value in the provided list is authoritative.  Where the list and your own recollection differ, the list is right and you are wrong -- copy the path, the format and the value from it character for character.  The rules below about choosing a format or working out what a value means apply only to a setting the list does not cover.`
	// windowsRuleNoADMXInstall is given with a third-party template.  The template is ~250-450KB of XML, far past what a
	// response can hold, so the model can't write the install command -- and what it writes in trying is a truncated
	// or invented template.
	windowsRuleNoADMXInstall = `Never write a ConfigOperations/ADMXInstall item, and never reproduce any part of a template.  The install command for each third-party template a profile uses is added after you return it.`
	// windowsRuleDeviceLockPasswords is given with the DeviceLock area, which holds two sets of password nodes under
	// lookalike names, and only one of them is the account password policy.
	windowsRuleDeviceLockPasswords = `The DeviceLock area holds two separate sets of password nodes, and they are not interchangeable.  MinimumPasswordLength, PasswordComplexity, PasswordHistorySize, MaximumPasswordAge and MinimumPasswordAge are Windows' own password policy for user accounts.  Use them for any request about what a password must be -- its length, complexity, history or age -- however it names the password: "password", "account password", "login password" and "device password" all mean this.  They do not depend on DevicePasswordEnabled, so set them without it.  The one node they can need is RelaxMinimumPasswordLengthLimits: Windows holds MinimumPasswordLength to 14 unless that node is also set to 1, so set it when the requested length is above 14 and leave it out otherwise.  Say in "caveats" that they apply only from Windows 11, version 22H2 or 23H2 with KB5053657, and version 24H2.  DevicePasswordEnabled and the nodes that need it (MinDevicePasswordLength, AlphanumericDevicePasswordRequired, MinDevicePasswordComplexCharacters and the rest) are the device lock, whose rules apply to a PIN as well as a password.  Use them for password requirements only when the request names a PIN, the device lock, or Windows 10, which the account nodes do not reach.  A request for something only the device lock has -- requiring a password to unlock the device at all, locking after idle time, acting on failed attempts -- still uses its nodes.  Never set nodes from both sets for the same requirement.  A note saying which set the profile used, and how to ask for the other, is added to "deliveryNotes" for you, so do not write one.`
	// windowsRulePassportForWork is given with the PassportForWork CSP.  {TenantId} is the Entra tenant the device is
	// joined to.  Neither the generator nor Fleet knows it for every host, and the placeholder deploys without
	// complaint and enforces nothing.
	windowsRulePassportForWork = `Every PassportForWork node under {TenantId} -- UsePassportForWork, the PINComplexity nodes, EnablePinRecovery and the rest -- applies only to devices joined to that Microsoft Entra tenant, and {TenantId} must be replaced with the tenant's ID: a GUID, written without braces.  Use these nodes only when the instructions give the tenant ID.  Otherwise never write one, and never write a placeholder in place of the ID.  Without a tenant ID, a PIN rule the device lock also has -- a minimum length, a numeric or alphanumeric PIN, history, expiration -- uses the device lock's nodes, with DevicePasswordEnabled set to 0.  Anything else under {TenantId} returns the "couldNotGenerateProfile" shape, saying that the instructions need to include the Microsoft Entra tenant ID.  PassportForWork nodes outside {TenantId}, such as Biometrics and DynamicLock, need no tenant ID.  Notes about the tenant and the device lock are added to "deliveryNotes" for you, so do not write one.`
	// windowsRuleWallpaperLock is given with ADMX_ControlPanelDisplay.  The lock fully holds only with an image set
	// too, which a request to lock the wallpaper rarely gives, and left to itself the model declines rather than
	// generate the lock alone.
	windowsRuleWallpaperLock = `A request to lock the desktop wallpaper or stop users changing it is ADMX_ControlPanelDisplay/CPL_Personalization_NoDesktopBackgroundUI, enabled, under ./User/ -- even when the request names no image, and its being @User is no reason to decline.  Set an image alongside it only when the request gives one, and never invent one.  A note saying the lock needs an image is added to "deliveryNotes" for you, so do not write one.`

	windowsReferenceWithoutNodes = `Windows CSP nodes, formats, and allowed values: https://learn.microsoft.com/en-us/windows/client-management/mdm/`
	// windowsReferenceWithNodes keeps the URL as somewhere a human can check the work, but it is no longer where the
	// model is told to get the settings from.
	windowsReferenceWithNodes = `Windows CSP nodes, formats, and allowed values: the nodes for this request are provided below -- https://learn.microsoft.com/en-us/windows/client-management/mdm/ is where a human can check them.`
)
