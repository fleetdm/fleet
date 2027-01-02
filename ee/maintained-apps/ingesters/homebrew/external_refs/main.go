package externalrefs

import (
	"fmt"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

var Funcs = map[string][]func(*maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error){
	"microsoft-word/darwin":             {MicrosoftVersionFromReleaseNotes},
	"microsoft-excel/darwin":            {MicrosoftVersionFromReleaseNotes},
	"microsoft-outlook/darwin":          {MicrosoftVersionFromReleaseNotes},
	"microsoft-powerpoint/darwin":       {MicrosoftVersionFromReleaseNotes},
	"microsoft-onenote/darwin":          {MicrosoftVersionFromReleaseNotes},
	"brave-browser/darwin":              {BraveVersionTransformer},
	"whatsapp/darwin":                   {WhatsAppInstallerURL},
	"google-chrome/darwin":              {ChromePKGInstaller},
	"google-drive/darwin":               {GoogleDriveVersionShortener},
	"google-ads-editor/darwin":          {GoogleAdsEditorVersionTransformer},
	"1password/darwin":                  {OnePasswordPKGInstaller},
	"zoom/darwin":                       {ZoomPKGInstaller},
	"slack/darwin":                      {SlackPKGInstaller},
	"omnissa-horizon-client/darwin":     {OmnissaHorizonVersionShortener},
	"8x8-work/darwin":                   {EightXEightWorkVersionShortener},
	"parallels/darwin":                  {ParallelsVersionShortener},
	"github/darwin":                     {GitHubDesktopVersionShortener},
	"camtasia/darwin":                   {CamtasiaVersionTransformer},
	"vivaldi/darwin":                    {VivaldiDMGInstaller},
	"warp/darwin":                       {WarpDirectInstaller},
	"android-studio/darwin":             {AndroidStudioVersionShortener},
	"microsoft-auto-update/darwin":      {MicrosoftAutoUpdateVersionShortener},
	"opera/darwin":                      {OperaVersionShortener},
	"twingate/darwin":                   {TwingateVersionShortener},
	"citrix-workspace/darwin":           {CitrixWorkspaceVersionShortener},
	"elgato-stream-deck/darwin":         {ElgatoStreamDeckVersionShortener},
	"filemaker-pro/darwin":              {FileMakerProVersionShortener},
	"lasso-app/darwin":                  {LassoInstallerURL},
	"royal-tsx/darwin":                  {RoyalTSXVersionTransformer},
	"sublime-text/darwin":               {SublimeVersionTransformer},
	"sublime-merge/darwin":              {SublimeVersionTransformer},
	"lens/darwin":                       {LensVersionTransformer},
	"grammarly-desktop/darwin":          {GrammarlyDesktopVersionShortener},
	"logitune/darwin":                   {LogiTunePKGInstaller},
	"anka-virtualization/darwin":        {AnkaVersionShortener},
	"onedrive/darwin":                   {OneDriveVersionShortener},
	"pd/darwin":                         {PdVersionTransformer},
	"smallstepagent/darwin":             {SmallstepAgentVersionTransformer},
	"raspberry-pi-imager/darwin":        {RaspberryPiImagerVersionTransformer},
	"sonos/darwin":                      {SonosVersionTransformer},
	"harmony-sase/darwin":               {HarmonySASEVersionShortener},
	"visual-studio-code/darwin":         {VSCodeUniversalInstaller},
	"shottr/darwin":                     {ShottrVersionTransformer},
	"utm/darwin":                        {UTMVersionTransformer},
	"outset/darwin":                     {OutsetVersionShortener},
	"updf/darwin":                       {UPDFInstallerHost},
	"expressvpn/darwin":                 {ExpressVPNVersionShortener},
	"cmux/darwin":                       {CmuxVersionShortener},
	"megasync/darwin":                   {MEGAsyncVersionShortener},
	"capcut/darwin":                     {CapCutVersionShortener},
	"devtoys/darwin":                    {DevToysVersionShortener},
	"fontlab/darwin":                    {FontLabVersionShortener},
	"memoryanalyzer/darwin":             {MemoryAnalyzerVersionShortener},
	"ndi-tools/darwin":                  {NDIToolsVersionShortener},
	"plex/darwin":                       {PlexVersionShortener},
	"plex-htpc/darwin":                  {PlexHTPCVersionShortener},
	"elgato-camera-hub/darwin":          {ElgatoCameraHubVersionShortener},
	"musescore/darwin":                  {MuseScoreVersionShortener},
	"shapr3d/darwin":                    {Shapr3DVersionShortener},
	"yacreader/darwin":                  {YACReaderVersionShortener},
	"adguard/darwin":                    {AdGuardVersionShortener, AdGuardVersionTrimmer},
	"numi/darwin":                       {NumiVersionShortener},
	"origami-studio/darwin":             {OrigamiStudioVersionShortener},
	"sqlpro-for-sqlite/darwin":          {SQLProVersionShortener},
	"sqlpro-studio/darwin":              {SQLProVersionShortener},
	"moom/darwin":                       {MoomVersionTrimmer},
	"opal-composer/darwin":              {OpalComposerVersionTrimmer},
	"plistedit-pro/darwin":              {PlistEditProVersionTrimmer},
	"rocketman-choices-packager/darwin": {RocketmanChoicesPackagerVersionTrimmer},
	"krita/darwin":                      {KritaVersionShortener},
	"4k-slideshow-maker/darwin":         {OpenMediaVersionShortener},
	"4k-stogram/darwin":                 {OpenMediaVersionShortener},
	"4k-video-downloader/darwin":        {OpenMediaVersionShortener},
	"4k-video-to-mp3/darwin":            {OpenMediaVersionShortener},
	"4k-youtube-to-mp3/darwin":          {OpenMediaVersionShortener},
	"google-earth-pro/darwin":           {GoogleEarthProVersionShortener},
	"disk-drill/darwin":                 {DiskDrillVersionShortener},
	"kdenlive/darwin":                   {KdenliveVersionShortener},
	"syncmate/darwin":                   {SyncMateVersionShortener},
	"bitrix24/darwin":                   {Bitrix24VersionShortener},
	"chrome-remote-desktop-host/darwin": {ChromeRemoteDesktopHostVersionShortener},
	"malwarebytes/darwin":               {MalwarebytesVersionShortener},
	"plex-media-server/darwin":          {PlexMediaServerVersionShortener},
	"sigmaos/darwin":                    {SigmaOSVersionShortener},
	"redcine-x-pro/darwin":              {REDCINEXProVersionShortener},
	"postgres-app/darwin":               {PostgresAppBundleIDs},
	"hoppscotch/darwin":                 {HoppscotchVersionTransformer},
	"adobe-acrobat-reader/darwin":       {AdobeAcrobatReaderManifestVersion},
}

func ChromePKGInstaller(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	// Override installer URL to use Google's PKG installer instead of Homebrew's DMG
	// Version is kept from Homebrew (not set to "latest")
	app.InstallerURL = "https://dl.google.com/dl/chrome/mac/universal/stable/gcem/GoogleChrome.pkg"
	// Set SHA256 to "no_check" since we're using a different installer URL than Homebrew
	app.SHA256 = "no_check"

	return app, nil
}

func OnePasswordPKGInstaller(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	// Override installer URL to use 1Password's Universal PKG installer instead of Homebrew's DMG
	// Version is kept from Homebrew (not set to "latest")
	app.InstallerURL = "https://downloads.1password.com/mac/1Password.pkg"
	// Set SHA256 to "no_check" since we're using a different installer URL than Homebrew
	app.SHA256 = "no_check"

	return app, nil
}

func SlackPKGInstaller(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	// Override installer URL to use Slack's Universal PKG installer instead of Homebrew's DMG
	// Version is kept from Homebrew (not set to "latest")
	app.InstallerURL = "https://slack.com/api/desktop.latestRelease?redirect=1&variant=pkg&arch=universal"
	// Set SHA256 to "no_check" since we're using a different installer URL than Homebrew
	app.SHA256 = "no_check"

	return app, nil
}

func ZoomPKGInstaller(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	// Override installer URL to use Zoom's Universal PKG installer instead of Homebrew's DMG
	// Version is kept from Homebrew (not set to "latest")
	app.InstallerURL = "https://zoom.us/client/latest/ZoomInstallerIT.pkg"
	// Set SHA256 to "no_check" since we're using a different installer URL than Homebrew
	app.SHA256 = "no_check"

	return app, nil
}

func LogiTunePKGInstaller(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	// Override installer URL to use Logitech's enterprise PKG installer instead of Homebrew's DMG,
	// which only contains a GUI installer app with no silent mode.
	// Version is kept from Homebrew (not set to "latest")
	app.InstallerURL = "https://software.vc.logitech.com/downloads/tune/LogiTuneInstaller.pkg"
	// Set SHA256 to "no_check" since we're using a different installer URL than Homebrew
	app.SHA256 = "no_check"

	return app, nil
}

func WhatsAppInstallerURL(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	// Override installer URL to always use the specified URL
	app.InstallerURL = "https://web.whatsapp.com/desktop/mac_native/release/?configuration=Release&src=whatsapp_downloads_page"
	// Set SHA256 to "no_check" since we're using a different installer URL than Homebrew
	app.SHA256 = "no_check"

	return app, nil
}

func EnrichManifest(app *maintained_apps.FMAManifestApp) {
	// Enrich the app manifest with additional metadata
	if enrichers, ok := Funcs[app.Slug]; ok {
		for _, enricher := range enrichers {
			var err error
			app, err = enricher(app)
			if err != nil {
				fmt.Printf("Error enriching app %s: %v\n", app.UniqueIdentifier, err)
			}
		}
	}
}
