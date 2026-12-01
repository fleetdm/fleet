// The server embeds these files with //go:embed and substitutes
// $MICROSOFT_STORE_ID + $PACKAGE_ID at install time via
// msstore.SubstituteStoreVariables. The admin edits the template in
// the UI; the live variables are filled in on the host, not in the UI.

// @ts-ignore
import installMsStore from "../../server/mdm/msstore/scripts/install_microsoft_store_app.ps1";
// @ts-ignore
import uninstallMsStore from "../../server/mdm/msstore/scripts/uninstall_microsoft_store_app.ps1";

export const getMsStoreDefaultInstallScript = (): string => installMsStore;
export const getMsStoreDefaultUninstallScript = (): string => uninstallMsStore;
