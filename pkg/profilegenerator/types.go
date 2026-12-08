package profilegenerator

// Platform is what a profile is generated for.  Each platform's profile type is decided by the generator.
type Platform string

const (
	// PlatformApple is generated as a declaration or a .mobileconfig, whichever Apple publishes the settings in.
	PlatformApple   Platform = "apple"
	PlatformWindows Platform = "windows"
	PlatformAndroid Platform = "android"
)

// ProfileType is the kind of document a generated profile is.
type ProfileType string

const (
	ProfileTypeMobileconfig ProfileType = "mobileconfig"
	ProfileTypeDDM          ProfileType = "ddm"
	ProfileTypeCSP          ProfileType = "csp"
	ProfileTypeAndroid      ProfileType = "android"
)
