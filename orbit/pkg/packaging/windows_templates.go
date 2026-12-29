package packaging

import (
	"text/template"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
)

// The same as the zerotouch package's SetupAccountName and SetupAccountDescription, which fleetctl doesn't import.
const (
	zeroTouchSetupAccountName        = "_fleetsetup"
	zeroTouchSetupAccountDescription = "Temporary account for Fleet zero-touch setup"
)

// Adapted from
// https://github.com/josephspurrier/goversioninfo/blob/master/testdata/resource/goversioninfo.exe.manifest
var ManifestXMLTemplate = template.Must(template.New("").Option("missingkey=error").Parse(
	`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity
    type="win32"
    name="Fleet osquery"
    version="{{.Version}}"
    processorArchitecture="{{.Arch}}"
  />
 <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
   <security>
     <requestedPrivileges>
       <requestedExecutionLevel
         level="asInvoker"
         uiAccess="false"/>
       </requestedPrivileges>
   </security>
 </trustInfo>
</assembly>`))

// Partially adapted from Launcher's wix XML in
// https://github.com/kolide/launcher/blob/master/pkg/packagekit/internal/assets/main.wxs.
var windowsWixTemplate = template.Must(template.New("").Option("missingkey=error").Parse(
	`<?xml version="1.0" encoding="UTF-8"?>
<Wix xmlns="http://schemas.microsoft.com/wix/2006/wi" xmlns:util="http://schemas.microsoft.com/wix/UtilExtension">
  <Product
    Id="*"
    Name="Fleet osquery"
    Language="1033"
    Version="{{.Version}}"
    Manufacturer="` + constant.AgentPublisher + `"
    UpgradeCode="` + constant.WindowsMSIUpgradeCode + `" >

    <Package
      Keywords='Fleet osquery'
      Description="Fleet osquery"
      InstallerVersion="500"
      Compressed="yes"
      InstallScope="perMachine"
      InstallPrivileges="elevated"
      Languages="1033" />

    <Property Id="REINSTALLMODE" Value="amus" />

    <Property Id="APPLICATIONFOLDER">
      <RegistrySearch Key="SOFTWARE\FleetDM\Orbit" Root="HKLM" Type="raw" Id="APPLICATIONFOLDER_REGSEARCH" Name="Path" />
    </Property>

    <Property Id="ARPNOREPAIR" Value="yes" Secure="yes" />
    <Property Id="ARPNOMODIFY" Value="yes" Secure="yes" />

    <Property Id="FLEET_URL" Value="{{ if .FleetURL }}{{ .FleetURL }}{{ end }}"/>
    <Property Id="FLEET_SECRET" Value="dummy" Hidden="yes"/>
    <Property Id="ENABLE_SCRIPTS" Value="{{ if .EnableScripts }}True{{ else }}False{{ end }}"/>
	<Property Id="FLEET_DESKTOP" Value="{{ if .Desktop }}True{{ else }}False{{ end }}"/>
    <Property Id="BYPASS_END_USER_AUTH" Value="{{ if .BypassEndUserAuth }}True{{ else }}False{{ end }}" Secure="yes"/>
    {{ if .EnableEndUserEmailProperty }}
		<Property Id="END_USER_EMAIL" Value="{{ if .EndUserEmail }}{{ .EndUserEmail }}{{ else }}dummy{{end}}"/>
    {{ end }}
    {{ if .EnableEUATokenProperty }}
		<Property Id="EUA_TOKEN" Value="dummy"/>
    {{ end }}

    <MediaTemplate EmbedCab="yes" />

    <Property Id="POWERSHELLEXE">
      <RegistrySearch Id="POWERSHELLEXE"
                      Type="raw"
                      Root="HKLM"
                      Key="SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell"
                      Name="Path" />
    </Property>

    <MajorUpgrade AllowDowngrades="yes" />

    <Directory Id="TARGETDIR" Name="SourceDir">
      <Directory Id="ProgramFiles64Folder">
        <Directory Id="ORBITROOT" Name="Orbit">
          <Component Id="C_ORBITROOT" Guid="A7DFD09E-2D2B-4535-A04F-5D4DE90F3863">
            <CreateFolder>
              <PermissionEx Sddl="O:SYG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)" />
            </CreateFolder>
          </Component>
          <Directory Id="ORBITBIN" Name="bin">
            <Directory Id="ORBITBINORBIT" Name="orbit">
              <Component Id="C_ORBITBIN" Guid="AF347B4E-B84B-4DD4-9C4D-133BE17B613D">
                <CreateFolder>
                  <PermissionEx Sddl="O:SYG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)" />
                </CreateFolder>
                <File Source="root\bin\orbit\{{ .NativePlatform }}\{{ .OrbitChannel }}\orbit.exe">
                  <PermissionEx Sddl="O:SYG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)" />
                </File>
                <!--
                  Orbit is configured through environment variables, not command-line arguments. The Service
                  Control Manager merges this per-service Environment value into the process environment on
                  every start, and orbit ignores variables it doesn't know, so downgrading to an orbit that
                  predates a setting can't fail on an unrecognized flag.
                  -->
                <RegistryValue Root="HKLM" Key="SYSTEM\CurrentControlSet\Services\Fleet osquery" Name="Environment" Type="multiString">
                  <MultiStringValue>ORBIT_ROOT_DIR=[ORBITROOT].</MultiStringValue>
                  <MultiStringValue>ORBIT_LOG_FILE=[System64Folder]config\systemprofile\AppData\Local\FleetDM\Orbit\Logs\orbit-osquery.log</MultiStringValue>
                  <MultiStringValue>ORBIT_FLEET_URL=[FLEET_URL]</MultiStringValue>
                  {{ if .FleetCertificate }}<MultiStringValue>ORBIT_FLEET_CERTIFICATE=[ORBITROOT]fleet.pem</MultiStringValue>{{ end }}
                  {{ if .EnrollSecret }}<MultiStringValue>ORBIT_ENROLL_SECRET_PATH=[ORBITROOT]secret.txt</MultiStringValue>{{ end }}
                  {{ if .Insecure }}<MultiStringValue>ORBIT_INSECURE=true</MultiStringValue>{{ end }}
                  {{ if .Debug }}<MultiStringValue>ORBIT_DEBUG=true</MultiStringValue>{{ end }}
                  {{ if .UpdateURL }}<MultiStringValue>ORBIT_UPDATE_URL={{ .UpdateURL }}</MultiStringValue>{{ end }}
                  {{ if .UpdateTLSServerCertificate }}<MultiStringValue>ORBIT_UPDATE_TLS_CERTIFICATE=[ORBITROOT]update.pem</MultiStringValue>{{ end }}
                  {{ if .DisableUpdates }}<MultiStringValue>ORBIT_DISABLE_UPDATES=true</MultiStringValue>{{ end }}
                  {{ if .DisableKeystore }}<MultiStringValue>ORBIT_DISABLE_KEYSTORE=true</MultiStringValue>{{ end }}
                  <MultiStringValue>ORBIT_UPDATE_INTERVAL={{ .OrbitUpdateInterval }}</MultiStringValue>
                  <MultiStringValue>ORBIT_FLEET_DESKTOP=[FLEET_DESKTOP]</MultiStringValue>
                  <MultiStringValue>ORBIT_DESKTOP_CHANNEL={{ .DesktopChannel }}</MultiStringValue>
                  {{ if .FleetDesktopAlternativeBrowserHost }}<MultiStringValue>ORBIT_FLEET_DESKTOP_ALTERNATIVE_BROWSER_HOST={{ .FleetDesktopAlternativeBrowserHost }}</MultiStringValue>{{ end }}
                  <MultiStringValue>ORBIT_ORBIT_CHANNEL={{ .OrbitChannel }}</MultiStringValue>
                  <MultiStringValue>ORBIT_OSQUERYD_CHANNEL={{ .OsquerydChannel }}</MultiStringValue>
                  <MultiStringValue>ORBIT_ENABLE_SCRIPTS=[ENABLE_SCRIPTS]</MultiStringValue>
                  {{ if and (ne .HostIdentifier "") (ne .HostIdentifier "uuid") }}<MultiStringValue>ORBIT_HOST_IDENTIFIER={{ .HostIdentifier }}</MultiStringValue>{{ end }}
                  {{ if .EnableEndUserEmailProperty }}<MultiStringValue>ORBIT_END_USER_EMAIL=[END_USER_EMAIL]</MultiStringValue>{{ else if .EndUserEmail }}<MultiStringValue>ORBIT_END_USER_EMAIL={{ .EndUserEmail }}</MultiStringValue>{{ end }}
                  {{ if .EnableEUATokenProperty }}<MultiStringValue>ORBIT_EUA_TOKEN=[EUA_TOKEN]</MultiStringValue>{{ end }}
                  {{ if .OsqueryDB }}<MultiStringValue>ORBIT_OSQUERY_DB={{ .OsqueryDB }}</MultiStringValue>{{ end }}
                  {{ if .DisableSetupExperience }}<MultiStringValue>ORBIT_DISABLE_SETUP_EXPERIENCE=true</MultiStringValue>{{ end }}
                  <MultiStringValue>ORBIT_BYPASS_END_USER_AUTH=[BYPASS_END_USER_AUTH]</MultiStringValue>
                  {{ if .WindowsZeroTouch }}<MultiStringValue>ORBIT_WINDOWS_ZERO_TOUCH=true</MultiStringValue>{{ end }}
                </RegistryValue>
                <!--
                  ##############################################################################################
                  NOTE: We've seen some system fail to install the MSI when using Account="NT AUTHORITY\SYSTEM"
                  ##############################################################################################
                  -->
                <ServiceInstall
                  Name="Fleet osquery"
                  Account="LocalSystem"
                  ErrorControl="ignore"
                  Start="auto"
                  Type="ownProcess"
                  Description="This service runs Fleet's osquery runtime and autoupdater (Orbit)."
                >
                  <util:ServiceConfig
                    FirstFailureActionType="restart"
                    SecondFailureActionType="restart"
                    ThirdFailureActionType="restart"
                    ResetPeriodInDays="1"
                    RestartServiceDelayInSeconds="1"
                  />
                </ServiceInstall>
                <ServiceControl
                  Id="StartOrbitService"
                  Name="Fleet osquery"
                  Start="install"
                  Stop="both"
                  Remove="uninstall"
                />
              </Component>
            </Directory>
          </Directory>
        </Directory>
      </Directory>
      {{ if .WindowsZeroTouch }}
      <!--
        Windows zero-touch: while this file exists, Windows setup doesn't open a command prompt for Shift+F10, which
        would get around the sign-in screen. fleetd deletes it once setup is done; uninstalling removes it too.
        -->
      <Directory Id="WindowsFolder">
        <Directory Id="WINDOWSSETUP" Name="Setup">
          <Directory Id="WINDOWSSETUPSCRIPTS" Name="Scripts">
            <Component Id="C_DISABLE_CMD_REQUEST" Guid="18468C1A-72BE-4123-8D09-600F7B64AFB7">
              <File Id="DisableCMDRequestTag" Name="DisableCMDRequest.TAG" Source="zero-touch\DisableCMDRequest.TAG" KeyPath="yes" />
            </Component>
          </Directory>
        </Directory>
      </Directory>
      {{ end }}
    </Directory>

    <SetProperty Id="CA_UninstallOsquery"
                 Before ="CA_UninstallOsquery"
                 Sequence="execute"
                 Value='&quot;[POWERSHELLEXE]&quot; -NoLogo -NonInteractive -NoProfile -ExecutionPolicy Bypass -File "[ORBITROOT]installer_utils.ps1" -uninstallOsquery' />

    <CustomAction Id="CA_UninstallOsquery"
                  BinaryKey="WixCA"
                  DllEntry="WixQuietExec64"
                  Execute="deferred"
                  Return="check"
                  Impersonate="no" />

   <SetProperty Id="CA_RemoveOrbit"
                 Before ="CA_RemoveOrbit"
                 Sequence="execute"
                 Value='&quot;[POWERSHELLEXE]&quot; -NoLogo -NonInteractive -NoProfile -ExecutionPolicy Bypass -File "[ORBITROOT]installer_utils.ps1" -uninstallOrbit' />

    <CustomAction Id="CA_RemoveOrbit"
                  BinaryKey="WixCA"
                  DllEntry="WixQuietExec64"
                  Execute="deferred"
                  Return="check"
                  Impersonate="no" />

   <SetProperty Id="CA_UpdateSecret"
                 Before ="CA_UpdateSecret"
                 Sequence="execute"
                 Value='&quot;[POWERSHELLEXE]&quot; -NoLogo -NonInteractive -NoProfile -ExecutionPolicy Bypass -File "[ORBITROOT]installer_utils.ps1" -updateSecret "[FLEET_SECRET]"' />

    <CustomAction Id="CA_UpdateSecret"
                  BinaryKey="WixCA"
                  DllEntry="WixQuietExec64"
                  Execute="deferred"
                  HideTarget="yes"
                  Return="check"
                  Impersonate="no" />

   <SetProperty Id="CA_WaitOrbit"
                 Before ="CA_WaitOrbit"
                 Sequence="execute"
                 Value='&quot;[POWERSHELLEXE]&quot; -NoLogo -NonInteractive -NoProfile -ExecutionPolicy Bypass Wait-Process -Name orbit -Timeout 30 -ErrorAction SilentlyContinue' />

    <CustomAction Id="CA_WaitOrbit"
                  BinaryKey="WixCA"
                  DllEntry="WixQuietExec64"
                  Execute="deferred"
                  Return="ignore"
                  Impersonate="no" />

   <SetProperty Id="CA_RemoveRebootPending"
                 Before ="CA_RemoveRebootPending"
                 Sequence="execute"
                 Value='&quot;[POWERSHELLEXE]&quot; -NoLogo -NonInteractive -NoProfile -ExecutionPolicy Bypass Remove-Item -Path "$Env:Programfiles\orbit\bin" -Recurse -Force' />

    <CustomAction Id="CA_RemoveRebootPending"
                  BinaryKey="WixCA"
                  DllEntry="WixQuietExec64"
                  Execute="deferred"
                  Return="ignore"
                  Impersonate="no" />

    <InstallExecuteSequence>
      <Custom Action='CA_RemoveOrbit' Before='RemoveFiles'>(NOT UPGRADINGPRODUCTCODE) AND (REMOVE="ALL")</Custom> <!-- Only happens during uninstall -->
      <Custom Action='CA_UninstallOsquery' After='InstallFiles'>NOT Installed AND NOT WIX_UPGRADE_DETECTED</Custom> <!-- Only happens during first install -->
      <Custom Action='CA_UpdateSecret' Before='InstallServices'>NOT Installed</Custom> <!-- It happens just before service creation -->
      <Custom Action="CA_WaitOrbit" Before="CA_RemoveRebootPending"/>
      <Custom Action="CA_RemoveRebootPending" Before='InstallFiles'>NOT Installed</Custom> <!-- It removes reboot pending Orbit files -->
    </InstallExecuteSequence>

    <Feature Id="Orbit" Title="Fleet osquery" Level="1" Display="hidden">
      <ComponentGroupRef Id="OrbitFiles" />
      <ComponentRef Id="C_ORBITBIN" />
      <ComponentRef Id="C_ORBITROOT" />
      {{ if .WindowsZeroTouch }}<ComponentRef Id="C_DISABLE_CMD_REQUEST" />{{ end }}
    </Feature>

  </Product>
</Wix>
`))

var windowsOsqueryEventLogTemplate = template.Must(template.New("").Option("missingkey=error").Parse(
	`<?xml version="1.0"?>
<instrumentationManifest xsi:schemaLocation="http://schemas.microsoft.com/win/2004/08/events eventman.xsd" xmlns="http://schemas.microsoft.com/win/2004/08/events" xmlns:win="http://manifests.microsoft.com/win/2004/08/windows/events" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:trace="http://schemas.microsoft.com/win/2004/08/events/trace">
	<instrumentation>
		<events>
			<provider name="FleetDM" guid="{F7740E18-3259-434F-9759-976319968900}" symbol="OsqueryWindowsEventLogProvider" resourceFileName="%systemdrive%\Program Files\Orbit\bin\osqueryd\windows\{{ .OsquerydChannel }}\osqueryd.exe" messageFileName="%systemdrive%\Program Files\Orbit\bin\osqueryd\windows\{{ .OsquerydChannel }}\osqueryd.exe">
				<events>
					<event symbol="DebugMessage" value="1" version="0" channel="osquery" level="win:Warning" task="LogMessage" opcode="MessageOpcode" template="_template_message" keywords="DebugWindowsEventLogMessage " message="$(string.osquery.event.1.message)"></event>
					<event symbol="InfoMessage" value="2" version="0" channel="osquery" level="win:Informational" task="LogMessage" opcode="MessageOpcode" template="_template_message" keywords="InfoWindowsEventLogMessage " message="$(string.osquery.event.2.message)"></event>
					<event symbol="WarningMessage" value="3" version="0" channel="osquery" level="win:Warning" task="LogMessage" opcode="MessageOpcode" template="_template_message" keywords="WarningWindowsEventLogMessage " message="$(string.osquery.event.3.message)"></event>
					<event symbol="ErrorMessage" value="4" version="0" channel="osquery" level="win:Error" task="LogMessage" opcode="MessageOpcode" template="_template_message" keywords="ErrorWindowsEventLogMessage " message="$(string.osquery.event.4.message)"></event>
					<event symbol="FatalMessage" value="5" version="0" channel="osquery" level="win:Critical" task="LogMessage" opcode="MessageOpcode" template="_template_message" keywords="FatalWindowsEventLogMessage " message="$(string.osquery.event.5.message)"></event>
				</events>
				<levels></levels>
				<tasks>
					<task name="LogMessage" symbol="WindowsEventLogMessage" value="1" eventGUID="{D3C2B9E0-4AFE-41BD-99BE-F00EE4DFEB17}"></task>
				</tasks>
				<opcodes>
					<opcode name="MessageOpcode" symbol="_opcode_message" value="10"></opcode>
				</opcodes>
				<channels>
					<channel name="osquery" chid="osquery" symbol="OsqueryWindowsEventLogChannel" type="Admin" enabled="true" message="$(string.osquery.channel.PrimaryWindowsEventLogChannel.message)"></channel>
				</channels>
				<keywords>
					<keyword name="InfoWindowsEventLogMessage" symbol="_keyword_info_message" mask="0x1"></keyword>
					<keyword name="WarningWindowsEventLogMessage" symbol="_keyword_warning_message" mask="0x2"></keyword>
					<keyword name="ErrorWindowsEventLogMessage" symbol="_keyword_error_message" mask="0x4"></keyword>
					<keyword name="FatalWindowsEventLogMessage" symbol="_keyword_fatal_message" mask="0x8"></keyword>
					<keyword name="DebugWindowsEventLogMessage" symbol="_keyword_debug_message" mask="0x10"></keyword>
				</keywords>
				<templates>
					<template tid="_template_message">
						<data name="Message" inType="win:AnsiString" outType="xs:string"></data>
						<data name="Location" inType="win:AnsiString" outType="xs:string"></data>
					</template>
				</templates>
			</provider>
		</events>
	</instrumentation>
	<localization>
		<resources culture="en-US">
			<stringTable>
				<string id="osquery.event.5.message" value="Fatal error"></string>
				<string id="osquery.event.4.message" value="Error"></string>
				<string id="osquery.event.3.message" value="Warning"></string>
				<string id="osquery.event.2.message" value="Information"></string>
				<string id="osquery.event.1.message" value="Debug"></string>
				<string id="osquery.channel.PrimaryWindowsEventLogChannel.message" value="osquery"></string>
				<string id="level.Warning" value="Warning"></string>
				<string id="level.Verbose" value="Verbose"></string>
				<string id="level.Informational" value="Information"></string>
				<string id="level.Error" value="Error"></string>
				<string id="level.Critical" value="Critical"></string>
			</stringTable>
		</resources>
	</localization>
</instrumentationManifest>
`))

var windowsPSInstallerUtils = template.Must(template.New("").Option("missingkey=error").Parse(
	`param(
  [switch] $uninstallOsquery = $false,
  [switch] $uninstallOrbit = $false,
  [switch] $stopOrbit = $false,
  [string] $updateSecret = "",
  [switch] $help = $false
)

#ErrorActionPreference valid values are as follows:
#  Break: Enter the debugger when an error occurs or when an exception is raised.
#  Continue: (Default) Displays the error message and continues executing.
#  Ignore: Suppresses the error message and continues to execute the command. The Ignore value is intended for per-command use, not for use as saved preference. Ignore isn't a valid value for the $ErrorActionPreference variable.
#  Inquire: Displays the error message and asks you whether you want to continue.
#  SilentlyContinue: No effect. The error message isn't displayed and execution continues without interruption.
#  Stop: Displays the error message and stops executing. In addition to the error generated, the Stop value generates an ActionPreferenceStopException object to the error stream.
#  Suspend: Automatically suspends a workflow job to allow for further investigation. After investigation, the workflow can be resumed. The Suspend value is intended for per-command use, not for use as saved preference. Suspend isn't a valid value for the $ErrorActionPreference variable.

$ErrorActionPreference = "Continue"


$code = @"
using Microsoft.Win32;
using System;
using System.IO;
using System.Runtime.InteropServices;
public class RegistryUtils
{

    [DllImport("kernel32.dll", SetLastError = true)]
    internal static extern IntPtr GetCurrentProcess();

    [DllImport("advapi32.dll", ExactSpelling = true, SetLastError = true)]
    internal static extern bool AdjustTokenPrivileges(IntPtr htok, bool disall,
        ref TokPriv1Luid newst, int len, IntPtr prev, IntPtr relen);

    [DllImport("advapi32.dll", ExactSpelling = true, SetLastError = true)]
    internal static extern bool OpenProcessToken(IntPtr h, int acc, ref IntPtr phtok);

    [DllImport("advapi32.dll", SetLastError = true)]
    internal static extern bool LookupPrivilegeValue(string host, string name, ref long pluid);

    [DllImport("advapi32.dll", SetLastError = true)]
    static extern int RegLoadKey(UInt32 hKey, String lpSubKey, String lpFile);

    [DllImport("advapi32.dll", SetLastError = true)]
    static extern int RegUnLoadKey(UInt32 hKey, string lpSubKey);

    [StructLayout(LayoutKind.Sequential, Pack = 1)]
    internal struct TokPriv1Luid
    {
        public int Count;
        public long Luid;
        public int Attr;
    }

    internal const int SE_PRIVILEGE_ENABLED = 0x00000002;
    internal const int SE_PRIVILEGE_DISABLED = 0x00000000;
    internal const int TOKEN_QUERY = 0x00000008;
    internal const int TOKEN_ADJUST_PRIVILEGES = 0x00000020;

    public static bool EnablePrivilege(string privilege, bool disable)
    {
        TokPriv1Luid tp;
        IntPtr htok = IntPtr.Zero;

        if (!OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES | TOKEN_QUERY, ref htok))
        {
            Console.WriteLine("EnablePrivilege - Failed to obtain handle to primary access token");
            return false;
        }

        tp.Count = 1;
        tp.Luid = 0;

        if (disable)
        {
            tp.Attr = SE_PRIVILEGE_DISABLED;
        }
        else
        {
            tp.Attr = SE_PRIVILEGE_ENABLED;
        }

        if (!LookupPrivilegeValue(null, privilege, ref tp.Luid))
        {
            Console.WriteLine("EnablePrivilege - Failed to lookup privilege {0}", privilege);
            return false;
        }

        if (!AdjustTokenPrivileges(htok, false, ref tp, 0, IntPtr.Zero, IntPtr.Zero))
        {
            Console.WriteLine("EnablePrivilege - Failed to modify privilege {0}", privilege);
            return false;
        }

        return true;
    }


    public static void LoadUsersHives()
    {
        try
        {
            if (EnablePrivilege("SeRestorePrivilege", false) && EnablePrivilege("SeBackupPrivilege", false))
            {
                string usersRoot = System.Environment.GetEnvironmentVariable("SystemDrive") + "\\users\\";
                string[] userDir = System.IO.Directory.GetDirectories(usersRoot, "*", System.IO.SearchOption.TopDirectoryOnly);

                foreach (string fullDirectoryName in userDir)
                {
                    string userDirName = new DirectoryInfo(fullDirectoryName).Name;
                    if (userDirName.Length == 0)
                    {
                        continue;
                    }

                    string targetFile = fullDirectoryName + "\\NTUSER.DAT";
                    if (!File.Exists(targetFile))
                    {
                        continue;
                    }

                    const uint HKEY_USERS = 0x80000003;
                    int retRegLoadKey = RegLoadKey(HKEY_USERS, userDirName, targetFile);
                    Console.WriteLine("RegLoadKey result was {0}", retRegLoadKey);
                }
            }
        }
        catch
        {

        }
    }

    public static void UnloadUsersHives()
    {
        try
        {
            if (EnablePrivilege("SeRestorePrivilege", false) && EnablePrivilege("SeBackupPrivilege", false))
            {
                string usersRoot = System.Environment.GetEnvironmentVariable("SystemDrive") + "\\users\\";
                string[] userDir = System.IO.Directory.GetDirectories(usersRoot, "*", System.IO.SearchOption.TopDirectoryOnly);

                foreach (string fullDirectoryName in userDir)
                {
                    var userDirName = new DirectoryInfo(fullDirectoryName).Name;
                    if (userDirName.Length == 0)
                    {
                        continue;
                    }

                    const uint HKEY_USERS = 0x80000003;
                    int retRegUnLoadKey = RegUnLoadKey(HKEY_USERS, userDirName);
                    Console.WriteLine("RegUnLoadKey result was {0}", retRegUnLoadKey);
                }
            }
        }
        catch
        {

        }
    }

    public static void RemoveOsqueryInstallationFromUserHives()
    {
        try
        {
            LoadUsersHives();

            foreach (var username in Registry.Users.GetSubKeyNames())
            {
                string targetKey = username + "\\SOFTWARE\\Microsoft\\Installer\\Products\\";
                RegistryKey rootKey = Registry.Users.OpenSubKey(targetKey, writable: true);

                if (rootKey != null)
                {
                    foreach (var productEntry in rootKey.GetSubKeyNames())
                    {
                        RegistryKey productKey = rootKey.OpenSubKey(productEntry);
                        if (productKey != null)
                        {
                            if ((string)productKey.GetValue("ProductName") == "osquery")
                            {
                                productKey.Close();
                                rootKey.DeleteSubKeyTree(productEntry);
                            }
                        }
                    }
                }
            }

            UnloadUsersHives();
        }
        catch (Exception ex)
        {
            Console.WriteLine("There was an exception when removing osquery installer from user hives: {0}", ex.ToString());
        }
    }
}
"@

Add-Type -TypeDefinition $code -Language CSharp

function Test-Administrator
{
    [OutputType([bool])]
    param()
    process {
        [Security.Principal.WindowsPrincipal]$user = [Security.Principal.WindowsIdentity]::GetCurrent();
        return $user.IsInRole([Security.Principal.WindowsBuiltinRole]::Administrator);
    }
}

function Do-Help {
  $programName = (Get-Item $PSCommandPath ).Name

  Write-Host "Usage: $programName (-uninstallOsquery|-uninstallOrbit|-stopOrbit|-updateSecret|-help)" -foregroundcolor Yellow
  Write-Host ""
  Write-Host "  Only one of the following options can be used. Using multiple will result in "
  Write-Host "  options being ignored."
  Write-Host "    -uninstallOsquery         Uninstall Osquery"
  Write-Host "    -uninstallOrbit           Uninstall Orbit"
  Write-Host "    -stopOrbit                Stop Orbit"
  Write-Host "    -updateSecret <secret>    Update Orbit secret"
  Write-Host "    -help                     Shows this help screen"

  Exit 1
}

# borrowed from Jeffrey Snover http://blogs.msdn.com/powershell/archive/2006/12/07/resolve-error.aspx
function Resolve-Error-Detailed($ErrorRecord = $Error[0]) {
  $error_message = "========== ErrorRecord:{0}ErrorRecord.InvocationInfo:{1}Exception:{2}"
  $formatted_errorRecord = $ErrorRecord | format-list * -force | out-string
  $formatted_invocationInfo = $ErrorRecord.InvocationInfo | format-list * -force | out-string
  $formatted_exception = ""
  $Exception = $ErrorRecord.Exception
  for ($i = 0; $Exception; $i++, ($Exception = $Exception.InnerException)) {
    $formatted_exception += ("$i" * 70) + "-----"
    $formatted_exception += $Exception | format-list * -force | out-string
    $formatted_exception += "-----"
  }

  return $error_message -f $formatted_errorRecord, $formatted_invocationInfo, $formatted_exception
}

#Stops Osquery service and related processes
function Stop-Osquery {

  $kServiceName = "osqueryd"

  # Stop Service
  Stop-Service -Name $kServiceName -ErrorAction "Continue"
  Start-Sleep -Milliseconds 1000

  # Ensure that no process left running
  Get-Process -Name $kServiceName -ErrorAction "SilentlyContinue" | Stop-Process -Force
}

#Stops Orbit service and related processes
function Stop-Orbit {

  # Stop Service
  Stop-Service -Name "Fleet osquery" -ErrorAction "Continue"
  Start-Sleep -Milliseconds 1000

  # Ensure that no process left running
  Get-Process -Name "orbit" -ErrorAction "SilentlyContinue" | Stop-Process -Force
  Get-Process -Name "osqueryd" -ErrorAction "SilentlyContinue" | Stop-Process -Force
  Get-Process -Name "fleet-desktop" -ErrorAction "SilentlyContinue" | Stop-Process -Force
  Get-Process -Name "fleet-sign-in-view" -ErrorAction "SilentlyContinue" | Stop-Process -Force
  Start-Sleep -Milliseconds 1000
}

#Updates Orbit secret
function Update-OrbitSecret {

  # Ensuring secret file is not empty
  if (-not ([string]::IsNullOrEmpty($updateSecret)) -and ($updateSecret -ne "dummy"))
  {
    Write-Host "Updating secret"
    $targetSecretFile = $Env:Programfiles + "\\Orbit\\secret.txt"

    # Same DACL a secret.txt bundled in the package gets (see wix/transform.go), set before writing. A new file is created
    # with it. An existing one is opened exclusively, without truncating it, while its DACL is replaced, so the change
    # covers every open of the file. If any step throws, the install fails and the file keeps its contents.
    $secretFileSecurity = New-Object System.Security.AccessControl.FileSecurity
    $secretFileSecurity.SetSecurityDescriptorSddlForm("D:PAI(A;;FA;;;SY)(A;;FA;;;BA)", [System.Security.AccessControl.AccessControlSections]::Access)
    if (Test-Path -LiteralPath $targetSecretFile) {
      $existingSecretFile = [System.IO.File]::Open($targetSecretFile, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::None)
      try {
        [System.IO.File]::SetAccessControl($targetSecretFile, $secretFileSecurity)
      } finally {
        $existingSecretFile.Dispose()
      }
    } else {
      [System.IO.File]::Create($targetSecretFile, 4096, [System.IO.FileOptions]::None, $secretFileSecurity).Dispose()
    }
    Set-Content -NoNewline -Path $targetSecretFile -Value $updateSecret

    Start-Sleep -Milliseconds 1000
  }
}


#Revove Orbit footprint from registry and disk
function Force-Remove-Orbit {

  try {

    #Stoping Orbit
    Stop-Orbit

    #Unregister the zero-touch sign-in screen components: left registered without fleetd, they keep the sign-in screen locked
    foreach ($key in @("Credential Providers", "Credential Provider Filters")) {
      Remove-Item -LiteralPath ("HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\" + $key + "\` + constant.WindowsCredentialProviderCLSID + `") -Recurse -Force -ErrorAction "SilentlyContinue"
    }
    Remove-Item -LiteralPath "HKLM:\SOFTWARE\Classes\CLSID\` + constant.WindowsCredentialProviderCLSID + `" -Recurse -Force -ErrorAction "SilentlyContinue"

    #Remove the hidden account that shows the zero-touch sign-in page, if fleetd created it. Best effort: Get-LocalUser isn't
    #on every supported Windows version, and the uninstall mustn't fail over it. If that account stays, it also stays hidden.
    if (Get-Command Get-LocalUser -ErrorAction "SilentlyContinue") {
      try {
        #The setup account's hiding entry, if the account is fleetd's own.
        $setupAccount = Get-LocalUser -Name '` + zeroTouchSetupAccountName + `' -ErrorAction "SilentlyContinue"
        if ($setupAccount -and $setupAccount.Description -ceq '` + zeroTouchSetupAccountDescription + `') {
          Remove-ItemProperty -LiteralPath "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList" -Name '` + zeroTouchSetupAccountName + `' -ErrorAction "SilentlyContinue"
        }
        $viewAccount = Get-LocalUser -Name '` + constant.WindowsSignInViewAccountName + `' -ErrorAction "SilentlyContinue"
        if ($viewAccount -and $viewAccount.Description -ceq '` + constant.WindowsSignInViewAccountComment + `') {
          Get-CimInstance -ClassName Win32_UserProfile -Filter "SID = '$($viewAccount.SID.Value)'" -ErrorAction "SilentlyContinue" | Remove-CimInstance -ErrorAction "SilentlyContinue"
          Remove-LocalUser -SID $viewAccount.SID -ErrorAction "Stop"
          Remove-ItemProperty -LiteralPath "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList" -Name '` + constant.WindowsSignInViewAccountName + `' -ErrorAction "SilentlyContinue"
        }
      }
      catch {
        Write-Host "Couldn't remove the zero-touch sign-in account: $_"
      }
    }

    #Remove the files fleetd keeps so a reset runs zero-touch again, the answer file first: without fleetd's MSI next to it a reset
    #would leave nobody able to sign in. An answer file fleetd didn't write is left alone, and one that can't be read keeps the MSI.
    #The service that installs fleetd after a reset goes in any case, or it would install fleetd again at the next boot.
    sc.exe delete ` + constant.WindowsZeroTouchResetService + ` 2>&1 | Out-Null
    $resetAnswer = "C:\Recovery\AutoApply\unattend.xml"
    $removeResetFiles = -not (Test-Path -LiteralPath $resetAnswer)
    if (-not $removeResetFiles) {
      try {
        if ([System.IO.File]::ReadAllText($resetAnswer).Contains('<!-- ` + constant.WindowsZeroTouchResetMarker + ` -->')) {
          Remove-Item -LiteralPath $resetAnswer -Force -ErrorAction "SilentlyContinue"
          $removeResetFiles = -not (Test-Path -LiteralPath $resetAnswer)
        } else {
          $removeResetFiles = $true
        }
      } catch {
        Write-Host "Couldn't read the reset answer file: $_"
      }
    }
    if ($removeResetFiles) {
      $resetFiles = @("zt-reset.ps1", "zt-install.ps1", "zt-fleetd.msi",
        "unattend.xml.tmp", "zt-reset.ps1.tmp", "zt-install.ps1.tmp", "zt-fleetd.msi.tmp")
      foreach ($name in $resetFiles) {
        Remove-Item -LiteralPath ("C:\Recovery\AutoApply\" + $name) -Force -ErrorAction "SilentlyContinue"
      }
    } else {
      Write-Host "Kept fleetd's reset files: if C:\Recovery\AutoApply\unattend.xml is fleetd's, remove it, or a reset installs fleetd again"
    }

    #Remove Service
    $service = Get-WmiObject -Class Win32_Service -Filter "Name='Fleet osquery'"
    if ($service) {
      $service.delete() | Out-Null
    }

    #Removing Program files entries
    $targetPath = $Env:Programfiles + "\\Orbit"
    Remove-Item -LiteralPath $targetPath -Force -Recurse -ErrorAction "Continue"

    #Remove HKLM registry entries
    Get-ChildItem "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall" -Recurse  -ErrorAction "SilentlyContinue" |  Where-Object {($_.ValueCount -gt 0)} | ForEach-Object {

      # fleetd's entry, also after fleetd renames it "Fleet" (other apps use that name, hence the publisher)
      $entryPath = $_.PSPath
      $properties = try { Get-ItemProperty -LiteralPath $entryPath -ErrorAction "SilentlyContinue" | Where-Object {($_.DisplayName -eq "Fleet osquery") -or (($_.DisplayName -eq "Fleet") -and ($_.Publisher -eq "` + constant.AgentPublisher + `"))} } catch { Write-Host "Skipping invalid registry entry at ${entryPath}: $_"; $null }
      if ($properties) {

        #Remove Registry Entries
        $regKey = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\" + $_.PSChildName

        Get-Item $regKey -ErrorAction "SilentlyContinue" | Remove-Item -Force -ErrorAction "SilentlyContinue"

        return
      }
    }
  }
  catch {
    Write-Host "There was a problem running Force-Remove-Orbit" -ForegroundColor Red
    Write-Host "====================================="
    Write-Host "$(Resolve-Error-Detailed)"
    Write-Host "====================================="
    return $false
  }

  return $true
}


#Revove Osquery footprint from registry and disk
function Force-Remove-Osquery {

  try {

    #Stoping Osquery
    Stop-Osquery

    #Remove Service
    $service = Get-WmiObject -Class Win32_Service -Filter "Name='osqueryd'"
    if ($service) {
      $service.delete() | Out-Null
    }

    #Remove HKLM registry entries and disk footprint
    Get-ChildItem "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall" -Recurse -ErrorAction "SilentlyContinue" |  Where-Object {($_.ValueCount -gt 0)} | ForEach-Object {

      # Filter for osquery entries
      $entryPath = $_.PSPath
      $properties = try { Get-ItemProperty -LiteralPath $entryPath -ErrorAction "SilentlyContinue" | Where-Object {($_.DisplayName -eq "osquery")} } catch { Write-Host "Skipping invalid registry entry at ${entryPath}: $_"; $null }
      if ($properties) {

        #Remove files from osquery location
        if ($properties.InstallLocation){
          Remove-Item -LiteralPath $properties.InstallLocation -Force -Recurse -ErrorAction "SilentlyContinue"
        }

        #Remove Registry Entries
        $regKey = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\" + $_.PSChildName
        Get-Item $regKey -ErrorAction "SilentlyContinue" | Remove-Item -Force -ErrorAction "SilentlyContinue"

        return
      }
    }

    #Remove user entries if present
    [RegistryUtils]::RemoveOsqueryInstallationFromUserHives()
  }
  catch {
    Write-Host "There was a problem running Force-Remove-Osquery" -ForegroundColor Red
    Write-Host "====================================="
    Write-Host "$(Resolve-Error-Detailed)"
    Write-Host "====================================="

    return $false
  }

  return $true
}

function Graceful-Product-Uninstall($productName) {

  try {

    if (!$productName) {
      Write-Host "Product name should be provided" -foregroundcolor Yellow
      return $false
    }

    if ($productName -eq "Fleet osquery") {
      Stop-Orbit
    } elseif ($productName -eq "osquery") {
      Stop-Osquery
    }

    # Grabbing the location of msiexec.exe
    $targetBinPath = Resolve-Path "$env:windir\system32\msiexec.exe"
    if (!(Test-Path $targetBinPath)) {
      Write-Host "msiexec.exe cannot be located." -foregroundcolor Yellow
      return $false
    }

    # Creating a COM instance of the WindowsInstaller.Installer COM object
    $Installer = New-Object -ComObject WindowsInstaller.Installer
    if (!$Installer) {
      Write-Host "There was a problem retrieving the installed packages." -foregroundcolor Yellow
      return $false
    }

    # Enumerating the installed packages
    $ProductEnumFlag = 7 #installed packaged enumeration flag
    $InstallerProducts = $Installer.ProductsEx("", "", $ProductEnumFlag);
    if (!$InstallerProducts) {
      Write-Host "Installed packages cannot be retrieved." -foregroundcolor Yellow
      return $false
    }

    # Iterating over the installed packages results and checking for osquery package
    ForEach ($Product in $InstallerProducts) {

        $ProductCode = $null
        $VersionString = $null
        $ProductPath = $null

        $ProductCode = $Product.ProductCode()
        $VersionString = $Product.InstallProperty("VersionString")
        $ProductPath = $Product.InstallProperty("ProductName")

        if ($ProductPath -like $productName) {
          Write-Host "Graceful uninstall of $ProductPath version $VersionString."  -foregroundcolor Cyan
          $InstallProcess = Start-Process $targetBinPath -ArgumentList "/quiet /x $ProductCode" -PassThru -Verb RunAs -Wait
          if ($InstallProcess.ExitCode -eq 0) {
            return $true
          } else {
            Write-Host "There was an error uninstalling osquery. Error code was: $($InstallProcess.ExitCode)." -foregroundcolor Yellow
            return $false
          }
        }
    }
  }
  catch {
    Write-Host "There was a problem running Graceful-Product-Uninstall" -ForegroundColor Red
    Write-Host "====================================="
    Write-Host "$(Resolve-Error-Detailed)"
    Write-Host "====================================="
  }

  return $false
}


function Main {

  try {
    # Is Administrator check
    if (-not (Test-Administrator)) {
      Write-Host "Please run this script with Admin privileges!" -foregroundcolor Red
      Exit -1
    }

    # Help commands
    if ($help) {
      Do-Help
      Exit -1
    }

    if ($uninstallOsquery) {
      Write-Host "About to uninstall Osquery." -foregroundcolor Yellow

      #if (Graceful-Product-Uninstall("osquery")) {
      if ($false) {
        Force-Remove-Osquery #best effort action to ensure cleanup after graceful uninstall
        Write-Host "Osquery was gracefully uninstalled." -foregroundcolor Cyan
        Exit 0

      } else {
        if (Force-Remove-Osquery) {
          Write-Host "Osquery was uninstalled." -foregroundcolor Cyan
          Exit 0
        } else {
          Write-Host "There was a problem uninstalling Osquery" -foregroundcolor Cyan
          Exit -1
        }
      }

    } elseif ($uninstallOrbit) {
      Write-Host "About to uninstall Orbit." -foregroundcolor Yellow

      #if (Graceful-Product-Uninstall("Fleet osquery")) {
      if ($false) {
        Force-Remove-Orbit #best effort action to ensure cleanup after graceful uninstall
        Write-Host "Orbit was gracefully uninstalled." -foregroundcolor Cyan
        Exit 0

      } else {
        if (Force-Remove-Orbit) {
          Write-Host "Orbit was uninstalled." -foregroundcolor Cyan
          Exit 0
        } else {
          Write-Host "There was a problem uninstalling Orbit" -foregroundcolor Cyan
          Exit -1
        }
      }

    } elseif ($stopOrbit) {
      Write-Host "About to stop Orbit and remove it from system." -foregroundcolor Yellow

      Stop-Orbit

      Write-Host "Orbit was stopped." -foregroundcolor Cyan
      Exit 0

    } elseif (-not ([string]::IsNullOrEmpty($updateSecret))) {
      Write-Host "About to update Orbit secret." -foregroundcolor Yellow

      Update-OrbitSecret

      Write-Host "Orbit secret update was called." -foregroundcolor Cyan
      Exit 0

    } else {
      Write-Host "Invalid option selected: please see -help for usage details." -foregroundcolor Red
      Do-Help
      Exit -1
    }
  } catch {
    Write-Host "There was a problem running installer entry point logic" -ForegroundColor Red
    Write-Host "====================================="
    Write-Host "$(Resolve-Error-Detailed)"
    Write-Host "====================================="
    Exit -1
  }
}

$null = Main
`))
