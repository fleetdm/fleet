// Mirror of server/mdm/msstore/scripts/*.ps1 in Carlo's BE PR #60233. Keep in sync: the server
// embeds those files with //go:embed and substitutes $MICROSOFT_STORE_ID + $PACKAGE_ID at install
// time via msstore.SubstituteStoreVariables. The admin edits this template; the live variables are
// filled in on the host, not in the UI.

// @ts-ignore
import installMsStore from "./scripts/ms_store/install_microsoft_store_app.ps1";
// @ts-ignore
import uninstallMsStore from "./scripts/ms_store/uninstall_microsoft_store_app.ps1";

export const getMsStoreDefaultInstallScript = (): string => installMsStore;
export const getMsStoreDefaultUninstallScript = (): string => uninstallMsStore;
