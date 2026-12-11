package profilegenerator

const androidProfileDescription = `Android Management API Policy in JSON format that enforces OS settings on Android devices`

var androidReferences = []string{
	`Android Management API Policy fields, types, and enum values: https://developers.google.com/android/management/reference/rest/v1/enterprises.policies`,
}

const androidSchemaDescription = "Provided context: every field of the Android Management API Policy, taken from Google's discovery\ndocument.  It describes the Policy that goes inside the \"configurationProfile\" string, not your response.\nEach line is `fieldName: type -- description`.  Indentation is nesting: a field ending in `{` is an object\nholding the indented fields beneath it, and one ending in `[{` is an array of such objects.  A type written as\nA|B|C lists every allowed enum value.  DEPRECATED marks a field Google has replaced.  This is the complete set:\na field that does not appear here does not exist."

// androidFleetRules are the Android rules that apply when Fleet asks.
var androidFleetRules = []string{
	`Fleet rejects a profile with "passwordPolicies" or "passwordRequirements" that holds a Fleet variable of any kind, since it enforces passcode settings during setup, before it knows which host it is.  When the instructions ask for a passcode setting and give a Fleet variable, even one for another setting such as a Wi-Fi password, return the "couldNotGenerateProfile" shape and say why: the passcode settings need a profile of their own.`,
}

var androidRules = []string{
	`Your response is always the response shape described below, never the Policy itself.  The Policy is a JSON object serialized into the "configurationProfile" string, for example "configurationProfile": "{\"screenCaptureDisabled\": true}".  Never put a Policy field at the top level of your response: a response without "configurationProfile" is discarded as a failed generation, however correct the Policy in it is.`,
	`Inside "configurationProfile", the top-level keys are Policy fields.  Do not wrap them in an envelope such as {"policy": ...}, and do not add keys that are not Policy fields.`,
	`Copy every field name verbatim from the provided schema.  A wrong key at the top level is rejected by name, but the same typo one level down inside an object is silently discarded -- the profile deploys and the setting is simply absent.`,
	`Build nested objects along the exact path the indentation shows.  Never flatten a nested field to the top level or invent an intermediate key.  When a field is an array of objects ([{), its value is a JSON array even when it holds one object.`,
	`Copy enum values character for character from the A|B|C list on that field's line, including case.  They are SCREAMING_SNAKE_CASE.  Enum values are not checked before the policy reaches Google, so a wrong-case or invented value passes every local check and then fails at delivery.`,
	`Match each value to the type the schema declares.  Booleans are JSON booleans, not the strings "true" and "false".  Integers are JSON numbers.  Fields marked "int64 as a quoted string", such as maximumTimeToLock in milliseconds, must be quoted strings even though they hold a number.`,
	`Never set a DEPRECATED field.  Its replacement is usually named in its own description or in a newer field's "Replaces ..." note.  The common ones, with the paths they are written at: cameraDisabled is cameraAccess, unmuteMicrophoneDisabled is microphoneAccess, passwordRequirements is passwordPolicies, wifiConfigDisabled is deviceConnectivityManagement.configureWifi, usbFileTransferDisabled is deviceConnectivityManagement.usbDataAccess, tetheringConfigDisabled is deviceConnectivityManagement.tetheringSettings, and debuggingFeaturesAllowed and safeBootDisabled are advancedSecurityOverrides.developerSettings.`,
	`If the requested setting is not a field in the provided schema, do not approximate with a similarly named field -- return the "couldNotGenerateProfile" shape and name the setting you could not find.`,
	`Software management, status reporting, disk encryption, kiosk mode, and setup-experience fields -- applications, statusReportingSettings, encryptionPolicy, kioskCustomization, setupActions, systemUpdate, and similar -- are commonly owned by the MDM rather than by a custom profile.  Still emit them when asked, and note in "deliveryNotes" that some MDMs manage these natively and will reject a profile that sets them.`,
	`Android installs system updates inside a daily maintenance window, never at an exact time.  A request to install them at a given time is a WINDOWED systemUpdate whose window starts then.  When the instructions give no end, end the window one hour later and say so in "deliveryNotes".`,
}
