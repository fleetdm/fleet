package msstore

import (
	_ "embed"
	"errors"
	"fmt"
	"regexp"

	"github.com/fleetdm/fleet/v4/pkg/file"
)

// DefaultInstallScript installs a Microsoft Store app for all users. Run it through SubstituteStoreVariables first.
//
//go:embed scripts/install_microsoft_store_app.ps1
var DefaultInstallScript string

// DefaultUninstallScript uninstalls a Microsoft Store app for all users. Run it through SubstituteStoreVariables first.
//
//go:embed scripts/uninstall_microsoft_store_app.ps1
var DefaultUninstallScript string

var (
	storeIDRegex           = regexp.MustCompile(`^[0-9A-Z]{12,14}$`)
	looseStoreIDRegex      = regexp.MustCompile(`^[0-9A-Za-z]{12,14}$`)
	hasLetterRegex         = regexp.MustCompile(`[A-Za-z]`)
	packageFamilyNameRegex = regexp.MustCompile(`^[A-Za-z0-9.-]{3,50}_[a-z0-9]{13}$`)

	storeIDVariableRegex = regexp.MustCompile(`((("\$MICROSOFT_STORE_ID")|(\$MICROSOFT_STORE_ID))(?P<suffix>\W|$))|(("\${MICROSOFT_STORE_ID}")|(\${MICROSOFT_STORE_ID}))`)
)

// LooksLikeStoreID reports whether s has the shape of a Microsoft Store ID. Apple Adam IDs are all digits and
// Android package IDs contain dots, so neither matches.
func LooksLikeStoreID(s string) bool {
	return looseStoreIDRegex.MatchString(s) && hasLetterRegex.MatchString(s)
}

// IsValidStoreID reports whether s is a well-formed Microsoft Store ID, in any case.
func IsValidStoreID(s string) bool {
	return looseStoreIDRegex.MatchString(s)
}

// IsPackageFamilyName reports whether s is a well-formed package family name, like OpenAI.Codex_2p2nqsd0c76g0.
func IsPackageFamilyName(s string) bool {
	return packageFamilyNameRegex.MatchString(s)
}

// SubstituteStoreVariables replaces $MICROSOFT_STORE_ID and $PACKAGE_ID in script with single-quoted literals. Both
// values are checked against allowlists first, since the result runs as SYSTEM on Windows hosts.
func SubstituteStoreVariables(script, storeID, packageFamilyName string) (string, error) {
	if !storeIDRegex.MatchString(storeID) {
		return "", fmt.Errorf("invalid Microsoft Store ID %q", storeID)
	}
	if !packageFamilyNameRegex.MatchString(packageFamilyName) {
		return "", errors.New("invalid Microsoft Store package family name")
	}
	script = storeIDVariableRegex.ReplaceAllString(script, fmt.Sprintf("'%s'${suffix}", storeID))
	return file.PackageIDRegex.ReplaceAllString(script, fmt.Sprintf("'%s'${suffix}", packageFamilyName)), nil
}
