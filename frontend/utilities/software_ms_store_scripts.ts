// The server embeds these files with //go:embed and substitutes
// $MICROSOFT_STORE_ID + $PACKAGE_ID at install time via
// msstore.SubstituteStoreVariables. The admin edits the template in
// the UI; the live variables are filled in on the host, not in the UI.

import installMsStore from "../../server/mdm/msstore/scripts/install_microsoft_store_app.ps1";
import uninstallMsStore from "../../server/mdm/msstore/scripts/uninstall_microsoft_store_app.ps1";

export const getMsStoreDefaultInstallScript = (): string => installMsStore;
export const getMsStoreDefaultUninstallScript = (): string => uninstallMsStore;

// Help copy shared by the Add Software form and the version modals. Keep
// the two surfaces identical so the admin sees the same explanation
// wherever they edit a Microsoft Store script.
export const MS_STORE_INSTALL_SCRIPT_HELP_TEXT =
  "PowerShell runs as SYSTEM on the host. $MICROSOFT_STORE_ID and $PACKAGE_ID are populated with the app's store ID and package family name at install time.";
export const MS_STORE_POST_INSTALL_SCRIPT_HELP_TEXT =
  "Currently, PowerShell scripts are supported.";
export const MS_STORE_UNINSTALL_SCRIPT_HELP_TEXT =
  "$PACKAGE_ID is replaced with the app's package family name. Currently, PowerShell scripts are supported.";
