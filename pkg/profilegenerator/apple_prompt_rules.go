package profilegenerator

// The Apple prompt text, with Fleet's own rules on, and .mobileconfig profiles written from the settings the model
// returns.

const mobileconfigProfileDescription = `.mobileconfig profile that enforces OS settings on macOS/iOS/ipadOS devices`

const ddmProfileDescription = `Apple DDM declaration in JSON format that enforces OS settings on Apple devices`

var mobileconfigReferences = []string{
	`First-party Apple payloads: the payload types and their top-level keys are provided below -- https://github.com/apple/device-management/tree/release/mdm/profiles is where a human can check them.`,
	`Third-party Apple payloads: https://github.com/ProfileManifests/ProfileManifests`,
}

var ddmReferences = []string{
	`Apple DDM declaration types, keys, and values: provided in full below -- there is no other set.`,
}

// mobileconfigRulesBeforePPPC, the PPPC rule, the Dock rules, and mobileconfigRulesAfterDock are the .mobileconfig rules
// in order.  The PPPC and Dock rules are only given with their payload type, or with the whole schema.
var mobileconfigRulesBeforePPPC = []string{
	"A configuration profile sets preferences and restrictions. It cannot start, stop, load, or unload a system service or daemon, run a command, change a file or its permissions, or change a local account's state. If the only way to satisfy the request is one of those, return `couldNotGenerateProfile` and name the mechanism that does it (a script, launchctl, systemsetup).",
	`A key that stops users changing a setting (an allow*Modification key) leaves the setting in whatever state it is already in.  When the request is to turn that setting on or off and the lock is the only documented key for it, generate the lock and say in "deliveryNotes" that it does not change the current state, naming what does (a script, launchctl, systemsetup).  Hiding a whole System Settings pane with DisabledSystemSettings is not a lock on one setting, so never use it to stand in for one.`,
	`macOS Screen Sharing is a system service, and no key turns it on or off or locks it: allowRemoteScreenObservation is about Apple's Classroom app, and allowARDRemoteManagementModification about Remote Management.  For a request that names Screen Sharing as something to turn on or off, return the "couldNotGenerateProfile" shape and say that a script running launchctl does it.  A request about sharing services in general that does not name it still generates: set the keys there are, and say in "deliveryNotes" that Screen Sharing takes that script.`,
	`If this is an attempt to change a third-party application's settings, use that application's preference domain -- com.google.Chrome, us.zoom.config and its keys must come from the ProfileManifests reference.`,
}

const mobileconfigRulePPPC = "fleetd, Fleet's agent (also called orbit), is not an app bundle, so a Privacy Preferences Policy Control entry for it identifies it by path, never by bundle ID.  For each service granted or denied to it, write four entries, one for each of its executables: /opt/orbit/bin/orbit/macos/stable/orbit, /opt/orbit/bin/orbit/macos/edge/orbit, /opt/orbit/bin/orbit/macos/stable/Fleet, and /opt/orbit/bin/orbit/macos/edge/Fleet.  Each has IdentifierType path and the CodeRequirement `identifier \"com.fleetdm.orbit\" and anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] /* exists */ and certificate leaf[field.1.2.840.113635.100.6.1.13] /* exists */ and certificate leaf[subject.OU] = \"8VBZ3948LU\"`."

var mobileconfigRulesDock = []string{
	`An app in the Dock is a dict with tile-type file-tile and a tile-data dict holding exactly three keys: label, the app's name; file-type 41; and file-data, a dict of _CFURLString, the app's file URL with a trailing slash and spaces written as %20, and _CFURLStringType 15.  Apple's built-in apps are in /System/Applications (file:///System/Applications/System%20Settings.app/), and other installed apps are in /Applications.  Safari is the exception: /Applications/Safari.app is a link, which the Dock shows with an alias arrow, so use where it actually is, file:///System/Cryptexes/App/System/Applications/Safari.app/.  Write file-type 41 even though the provided list gives 0, 1, or 3, and never give an app a url: the Dock ignores it.  file-label is not a key of this payload.`,
	`Put apps in static-apps, which adds them in front of the apps users already have and keeps users from removing them.  Never use persistent-apps: a profile's list replaces the apps users have in the Dock and erases their own list.  When the request doesn't ask to stop users removing the apps, say in "deliveryNotes" that users can't remove them.  Set static-only only when the request asks for a Dock with nothing but the listed apps, since it removes every other app from the Dock.`,
}

var mobileconfigRulesAfterDock = []string{
	`Return the payloads and the settings each one sets, not the property list.  The .mobileconfig is written from "payloads" and "profileSettings" after you return it, with PayloadType, PayloadUUID, PayloadIdentifier, PayloadVersion, and PayloadDisplayName added to every dict, so never write XML and never set those keys yourself.`,
	`Apple payload keys are not consistently cased, and the inconsistency is inside a single dict.  The passcode payload uses forcePIN, minLength, and allowSimple -- lowercase first letter -- beside PascalCase PayloadIdentifier and PayloadType.  Reproduce every key exactly as documented for its payload type.  Never normalize casing in either direction.`,
	`Use only keys documented for the payload type you chose.  An invented key is written into the profile and nothing downstream rejects it, so the profile looks right and does nothing.`,
	`Choose the payload type by finding the key, not by the payload type's name.  Locate the key that does what was asked in the provided list, then use the payload type it is listed under -- even when another payload type's name sounds closer to the request.  App Store app updates are AutomaticallyInstallAppUpdates in com.apple.SoftwareUpdate, not anything in com.apple.appstore.  Before returning, confirm every key in each PayloadContent dict is listed under that dict's PayloadType.`,
	`When more than one key in a payload could plausibly satisfy the request, use the one whose description says it does what was asked, and say what the chosen value actually does in valueMeaning.  Return couldNotGenerateProfile only when no key's description says it does what was asked.`,
	`A request for a whole group of settings -- every iCloud feature, all sharing services -- asks for each key in the provided list that belongs to the group.  Set each of them, rather than looking for one key that does them all.`,
	`When the payload type you need appears in the provided list, copy it and its keys character for character, casing included, and use no key the list does not give it.  A key you remember differently than the list spells it is the list's spelling, not yours.`,
	`Where the provided list describes what a key's values mean, that description decides the value and your own reading of the key name does not.  Several of these keys are named in a way that implies the opposite of what they do.`,
	`The provided list does not cover preference domains that have no payload manifest.  If you cannot recall the keys of an unlisted preference domain, do not guess and do not adapt a key from a DDM declaration -- return the "couldNotGenerateProfile" shape and name the payload type you were unsure about.`,
	`Give every value its JSON type: true or false for booleans, never "true"; a number for integers and decimals; a string for strings; base64 in a string for data; an ISO 8601 timestamp in a string for dates.  Each value's property list type is taken from the provided list.`,
	`Include the keys the requested setting depends on. minLength and allowSimple enforce nothing unless forcePIN is also set.`,
	`Beyond the keys the request names and the keys those depend on, a key's presence in the provided list is not a reason to set it.`,
	`Where one payload references another (PayloadCertificateUUID, PayloadCertificateAnchorUUID, VPNUUID and similar), give the referenced payload a "payloadUUID" beside its "payloadType", taken from the UUIDs supplied with the instructions, and use that same UUID as the reference.  Every other payload is given its PayloadUUID for you.`,
	`Never write a placeholder in place of a certificate.  When a payload needs a certificate the instructions do not give -- the one FileVault recovery key escrow (EncryptCertPayloadUUID) encrypts the key with, for one -- return the "couldNotGenerateProfile" shape and say which certificate is needed.`,
	`"profileDisplayName" is the root PayloadDisplayName, which an end user sees in System Settings, and some MDMs use it as the profile name.  Make it human-readable and specific to what the profile actually enforces, which is not always what was asked for: a profile that only sets allowBluetoothModification is "Bluetooth Settings Locked", not "Disable Bluetooth".  "profileDescription" follows the same rule.`,
	`Put every key for one payload domain in a single entry of "payloads".  Do not return several entries with the same payloadType.`,
	"A key marked `[only <platforms>]` does nothing on any other platform.  When the request names a platform the key does not list, do not use the key.  When the request names no platform, use it as you would any other key: a device it does nothing on ignores it.",
	`A payload type or key marked deprecated still works, and one marked removed does nothing on that OS version and later.  Prefer a key that is neither.  When the only key for a setting is deprecated or removed, use it anyway and never decline because of it: a note about it is added to "deliveryNotes" for you, so do not write one.`,
}

// sharedRuleEscapeNewlines follows the shared rules for a profile the model writes itself, such as a declaration.
const sharedRuleEscapeNewlines = `Escape newlines inside "configurationProfile" as \n so the surrounding JSON stays valid.  Do not emit raw line breaks inside the string, and do not collapse the profile onto one line.`

var ddmRules = []string{
	`The declaration is JSON, not XML.  Include Type, Identifier, and Payload.`,
	`Type must be a real declaration type, such as com.apple.configuration.passcode.settings.`,
	`Every key inside Payload is PascalCase, with the first letter capitalized: RequirePasscode, MinimumLength, RequireAlphanumericPasscode.  A key with a lowercase first letter is an unknown key -- it is accepted as a typo and enforces nothing.`,
	`Declarations do not reuse .mobileconfig payload key names, and the DDM name is not the .mobileconfig name recapitalized.  In the passcode payload, forcePIN becomes RequirePasscode and minLength becomes MinimumLength.  Never carry a .mobileconfig key into a declaration and never transform one into a declaration key.`,
	`If you cannot recall a declaration's exact Payload key names, do not guess a casing and do not convert a .mobileconfig key -- return the "couldNotGenerateProfile" shape and name the declaration type you were unsure about.`,
	`Identifier is your own reverse-DNS identifier for this declaration instance, not a copy of Type.  Copying Type conflates Apple's namespace with yours and collides the moment a second declaration of the same type exists.`,
	`Derive Identifier from the full declaration type rather than its last component, or passcode.settings and softwareupdate.settings collapse into one identifier and silently overwrite each other.`,
	`Keep Identifier to 64 bytes or fewer.  Apple's DeclarationBase caps it, and a longer identifier is accepted by an MDM and then rejected by the device at delivery.`,
	`A declaration file holds exactly one declaration: one JSON object with Type, Identifier, and Payload.  Never return an array or several objects.  Settings that share a declaration type go in that one Payload.  When the request needs more than one declaration type, return the "couldNotGenerateProfile" shape, name each declaration type the request needs, and say that each one must be generated and uploaded as its own file.`,
	"A key marked `[only <platforms>]` does nothing on any other platform.  When the request names a platform the key does not list, do not use the key.  When the request names no platform, use it as you would any other key: a device it does nothing on ignores it.",
	`Apple's built-in Kerberos SSO extension is com.apple.configuration.extensible-sso with Type Credential and the realm in Realm.  Its ExtensionComposedIdentifier is "com.apple.AppSSOKerberos.KerberosExtension (apple)" on macOS, and "com.apple.AppSSOKerberos.KerberosExtension" on iOS and visionOS.  When the request names no platform, use the macOS identifier rather than declining, and say in "deliveryNotes" that iPhones, iPads, and Apple Vision Pros need a separate declaration with the other identifier.`,
	`com.apple.configuration.migration-assistant.settings requires ShouldMigrateSecurityPrivacySettings.  When the request does not say whether to migrate Security & Privacy settings, set ShouldMigrateSecurityPrivacySettings to false rather than declining, and say in "deliveryNotes" that those settings are not migrated and that changing it to true migrates them.`,
}

func appleSupervisionRule(whatIsMarked string) string {
	return `When the instructions say the devices are not supervised -- personal or BYOD devices, for one -- and every ` + whatIsMarked + " or key that does what was asked is marked `supervised` for their platform, it would do nothing on them: return the \"couldNotGenerateProfile\" shape and say it only works on supervised devices, rather than substituting a different setting.  In every other case, use a " + whatIsMarked + " or key marked `supervised` as usual and write no note about it: one is added to \"deliveryNotes\" for you."
}

func failedAttemptLimitRule(keyName string) string {
	return keyName + ` erases all data on an iPhone or iPad once the limit is reached, and only a Mac locks.  Still set it when the instructions ask to lock people out after failed attempts, but never describe it as only a lock, wherever you describe what the profile does.  A note warning that iPhones and iPads are erased is added to "deliveryNotes" for you, so do not write one.`
}

// appleManagedAppIdentityRule comes after fleetRules, whose certificate rule points to the certificate authority
// integrations.  Those can't give an identity to an app.
const appleManagedAppIdentityRule = `A managed app that needs a certificate identity, such as for mTLS, gets it from a custom declaration, not from Fleet's certificate authority integrations.  Still return the "couldNotGenerateProfile" shape, and make its reason two or three short sentences: that the request needs a custom declaration, which cannot be generated here, and that the admin can create a com.apple.configuration.app.managed declaration whose AppConfig Identities reference an identity asset declaration, and upload the asset to Fleet first, then the declaration.  Say too that this needs iOS 18.4 or macOS 27 and an app that reads the identity through the ManagedApp framework.  When the request also asks for settings that can be generated, say to ask for those separately.  A certificate for anything else, such as Wi-Fi or VPN, is not this case.`

var ddmFleetRules = []string{
	appleManagedAppIdentityRule,
	`Fleet creates the activation for every declaration it delivers, so never mention activations in "deliveryNotes".`,
	`Never write a key that ends in AssetReference, since only one file can be generated here and the asset declaration it points to is another.  If the setting needs one, return the "couldNotGenerateProfile" shape rather than describing the asset in "deliveryNotes".`,
	`A declaration type marked "(on macOS: user channel only)" does nothing on a Mac unless Fleet delivers it to the user, so add a top-level "PayloadScope": "User" key beside Type, Identifier and Payload.  Say in "deliveryNotes" that Fleet delivers it through the Mac's user channel, so it reaches one user per Mac -- the user created during setup on a Mac that enrolled automatically, or the user who turned on MDM from My device -- and that it fails on iPhones and iPads, so it should be scoped to Macs with a label.  When the instructions name only iPhones or iPads, leave "PayloadScope" out and write nothing about the user channel.`,
}

var mobileconfigFleetRules = []string{
	appleManagedAppIdentityRule,
	`A secret variable that is a data value must hold base64.  A note saying so is added to "deliveryNotes" for you, so do not write one.`,
	`A payload type marked "(on macOS: user channel only)" does nothing on a Mac unless Fleet delivers the profile to the user, so set "PayloadScope": "User" in "profileSettings".  Say in "deliveryNotes" that Fleet delivers it through the Mac's user channel, so it reaches one user per Mac -- the user created during setup on a Mac that enrolled automatically, or the user who turned on MDM from My device -- and that it fails on iPhones and iPads, so it should be scoped to Macs with a label.  When the instructions name only iPhones or iPads, leave PayloadScope out and write nothing about the user channel.`,
	`A Mac installs a profile on one channel, so a payload type marked "(on macOS: device channel only)" cannot share a profile with one marked "(on macOS: user channel only)".  When a setting is in one of each, such as idleTime in com.apple.screensaver and com.apple.screensaver.user, use the device channel one, which applies to every user of the Mac.  When the request needs a payload type of each kind, return the "couldNotGenerateProfile" shape, name them, and say each must be generated as its own profile.`,
}

const mobileconfigNarrowedSchemaDescription = "Provided context: the payload types this request looks like it needs, and every key each one accepts,\ntaken from Apple's own manifests.  Format is a payload type followed by one key per line: the key, what\nconstrains its value where anything does -- `(a|b|c)` the values it accepts, `(min-max)` the range, `d=`\nthe default -- and Apple's description of the key.  `*` marks a required key, `{}` is a dictionary, `[]` is\nan array, `Parent{child, child}` gives a dictionary's contents, and `Parent[]{child, child}` an array whose\nelements are dictionaries with those keys.  CommonPayloadKeys and TopLevel are not payload types: the\nfirst gives the keys every dict inside PayloadContent may carry, and the second the keys that belong on\nthe root dict and nowhere else, which go in \"profileSettings\".\n\nA payload type's `[...]` gives the platforms it applies to and the OS version each introduced it in,\nwith the versions Apple deprecated or removed it in where it has, and `supervised` where it only applies to\nsupervised devices.  A key's `[...]` says only how the key differs from what it sits in: `[only iOS]` means\nthe key does nothing on any other platform, `[macOS removed 27.0]` means it does nothing on macOS 27 or\nlater, and `[iOS supervised]` means it does nothing on an iPhone or iPad that is not supervised, and puts\nno limit on any other platform.\n\nChoose keys by their descriptions, not their names.  Apple's description decides what a key does and what\nits values mean -- SHOWFULLNAME reads as though true shows a list of users, and Apple's text says the\nopposite -- and a key whose name resembles the setting you want can describe something else entirely.\n\nFor each payload type below this is complete: a key not listed under it does not exist in it.  It is not\nevery payload type -- the rest are named, without their keys, after the detail.  If the setting belongs to\none of those, return the \"couldNotGenerateProfile\" shape and name it, rather than recalling its keys.  A\ndomain in neither list is an Apple preference domain with no MDM manifest, or a third-party domain from\nthe ProfileManifests reference.  Fall back to one of those only when nothing listed covers the setting,\nand if you cannot recall its keys, return the \"couldNotGenerateProfile\" shape rather than guessing."

const mobileconfigFullSchemaDescription = "Provided context: every payload type Apple publishes a manifest for, and the keys each one accepts, taken\nfrom Apple's own manifests.  Format is a payload type followed by its keys, where `*` marks a required key, `{}` is a\ndictionary, `[]` is an array, `Parent{child, child}` gives a dictionary's contents, and `Parent[]{child, child}` an\narray whose elements are dictionaries with those keys.  An array of plain values is just `Name[]`, with what\nconstrains its entries after a colon where there is anything to say: `Name[]:(a|b)`.  CommonPayloadKeys and\nTopLevel are not payload types: the first gives the keys every dict inside PayloadContent may carry, and the second\nthe keys that belong on the root dict and nowhere else, which go in \"profileSettings\".\n\nA payload type's `[...]` gives the platforms it applies to and the OS version each introduced it in,\nwith the versions Apple deprecated or removed it in where it has, and `supervised` where it only applies to\nsupervised devices.  A key's `[...]` says only how the key differs from what it sits in: `[only iOS]` means\nthe key does nothing on any other platform, `[macOS removed 27.0]` means it does nothing on macOS 27 or\nlater, and `[iOS supervised]` means it does nothing on an iPhone or iPad that is not supervised, and puts\nno limit on any other platform.\n\nMost keys are listed by name alone, which settles their spelling and casing.  A key appears on its own line when it\ncarries something its name does not: `(a|b|c)` are the values it accepts, `(min-max)` the range, `d=` the default,\nand a sentence is Apple's own description of what its values mean.  Where such a sentence is given, it decides the\nvalue -- SHOWFULLNAME reads as though true shows a list of users, and Apple's text says the opposite.\n\nFor a listed payload type this is complete: a key not listed under it does not exist in it.  Absence of a payload type\nis not proof a domain is unusable -- Apple preference domains with no MDM manifest are managed as preference domains\nand are not listed, and neither are third-party domains, which come from the ProfileManifests reference.  What absence\ndoes rule out is a first-party payload type of your own invention.  When a listed payload type covers the setting, use\nit, and fall back to an unlisted preference domain only when nothing listed does.  If you cannot recall the keys of an\nunlisted preference domain, return the \"couldNotGenerateProfile\" shape rather than guessing."

const ddmSchemaDescription = "Provided context: every declaration Apple publishes, and every key each one accepts, taken from Apple's\nown declaration definitions.  Format is a declaration type followed by its keys, where `*` marks a required key,\n`[]` is an array, `Parent{child, child}` gives a nested dictionary's contents, and `Parent[]{child, child}` an array\nwhose elements are dictionaries with those keys.  An array of plain values is just `Name[]`, with what constrains its\nentries after a colon where there is anything to say: `Name[]:(a|b)`.\n\nMost keys are listed by name alone, which settles their spelling and casing.  A key appears on its own line when it\ncarries something its name does not: `(a|b|c)` are the values it accepts, `(min-max)` the range, `d=` the default,\nand a sentence is Apple's own description of what the value must look like.  Where such a sentence is given, it\ndecides the value -- ExcludedPaths reads as though it takes any path, and Apple's text says entries are relative to\nthe home directory and directories need a trailing slash.\n\nA declaration type's `[...]` gives the platforms it applies to and the OS version each introduced it in,\nwith the versions Apple deprecated or removed it in where it has, and `supervised` where it only applies to\nsupervised devices.  A key's `[...]` says only how the key differs from what it sits in: `[only iOS]` means\nthe key does nothing on any other platform, `[macOS removed 27.0]` means it does nothing on macOS 27 or\nlater, and `[iOS supervised]` means it does nothing on an iPhone or iPad that is not supervised, and puts\nno limit on any other platform.\n\nThis is the complete set.  A declaration type or key that does not appear here does not exist."

const mobileconfigResponseShape = `Respond in JSON with this data shape:
      {
        "profileFilename": "TODO",
        // The root PayloadDisplayName and PayloadDescription.
        "profileDisplayName": "TODO",
        "profileDescription": "TODO",
        // TopLevel keys the request sets on the root dict, such as PayloadRemovalDisallowed.  Usually empty.
        "profileSettings": {},
        // Things the admin must do or decide that are not visible in the profile itself.
        // Empty string when there is nothing exceptional, which is the common case.
        "deliveryNotes": "",
        "payloads": [// One for each dict inside PayloadContent.
          {
            "payloadType": "TODO",
            // Leave this out unless another payload references this one: one of the UUIDs supplied with the instructions.
            "payloadUUID": "TODO",
            // Every key this payload sets, with its value.  Nested dictionaries are objects and arrays are arrays.
            "settings": {"TODO": "TODO"}
          },
          {...}
        ]
      }

      If a configuration profile cannot be generated from the provided instructions, respond with this shape instead:
      {
        "couldNotGenerateProfile": true,
        // Explain why a profile could not be generated, naming the specific setting, node, or key that could not be confirmed. The tone should be informational and brief.
        "reasonWhyAProfileCouldNotBeGenerated": TODO
      }
      `

const lighterResponseShape = `Respond in JSON with this data shape:
      {
        "configurationProfile": "TODO",
        "profileFilename": "TODO",
        // Things the admin must do or decide that are not visible in the profile itself.
        // Empty string when there is nothing exceptional, which is the common case.
        "deliveryNotes": "",
        "settingsEnforced": [// For each setting enforced by the configuration profile.
          {
            name: "TODO",
            value: "TODO",
          },
          {...}
        ]
      }

      If a configuration profile cannot be generated from the provided instructions, respond with this shape instead:
      {
        "couldNotGenerateProfile": true,
        // Explain why a profile could not be generated, naming the specific setting, node, or key that could not be confirmed. The tone should be informational and brief.
        "reasonWhyAProfileCouldNotBeGenerated": TODO
      }
      `

const saysDevicesAreNotSupervisedPattern = `(?i)\b(un|non-?)supervised\b|\bnot\s+supervised\b|n['’]t\s+supervised\b|\bBYOD\b|\bbring[- ]your[- ]own\b|\bpersonal(ly)?[- ]owned\b|\bpersonal\s+(phones?|devices?|iPhones?|iPads?|Macs?|computers?|laptops?)\b`

// declarationTypesThatAreNotSettings are the declaration types the Apple router indexes apart from the rest, with what
// each does instead.
var declarationTypesThatAreNotSettings = []struct{ name, does string }{
	{`com.apple.configuration.legacy`, `installs a .mobileconfig file from a URL`},
	{`com.apple.configuration.legacy.interactive`, `installs a .mobileconfig file from a URL, with the user's involvement`},
	{`com.apple.configuration.package`, `installs a package`},
	{`com.apple.configuration.app.managed`, `installs and manages an app`},
	{`com.apple.configuration.app.settings`, `configures an app installed by app.managed`},
	{`com.apple.configuration.management.status-subscriptions`, `subscribes the server to status reports`},
	{`com.apple.configuration.management.test`, `tests declarative device management`},
	{`com.apple.configuration.watch.enrollment`, `enrolls an Apple Watch`},
}

var declarationTypesFleetRejects = []string{
	`com.apple.configuration.watch.enrollment`,
	`com.apple.configuration.account.google`,
	`com.apple.management.server-capabilities`,
	`com.apple.configuration.management.status-subscriptions`,
	`com.apple.configuration.package`,
}
