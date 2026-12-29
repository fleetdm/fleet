# Locates Logi Options+ from the registry and runs its uninstaller silently,
# then removes the Logi Plugin Service that Logi Options+ installs separately.
#
# The Logi Plugin Service uninstaller fails outside a signed-in user's session,
# so a user must be signed in to a host that has it.

$softwareNameLike = "*Logi Options*"

$paths = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

$exitCode = 0

$sessionRunner = @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;

public static class FleetSessionRunner {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    struct STARTUPINFO {
        public int cb;
        public string reserved, desktop, title;
        public int x, y, xSize, ySize, xChars, yChars, fill, flags;
        public short showWindow, reserved2;
        public IntPtr reserved3, stdIn, stdOut, stdErr;
    }

    [StructLayout(LayoutKind.Sequential)]
    struct PROCESS_INFORMATION {
        public IntPtr process, thread;
        public int processId, threadId;
    }

    [DllImport("advapi32.dll", SetLastError = true)]
    static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);
    [DllImport("advapi32.dll", SetLastError = true)]
    static extern bool DuplicateTokenEx(IntPtr token, uint access, IntPtr attributes, int level, int type, out IntPtr copy);
    [DllImport("advapi32.dll", SetLastError = true)]
    static extern bool SetTokenInformation(IntPtr token, int infoClass, ref int info, int length);
    [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern bool CreateProcessAsUserW(IntPtr token, string application, string commandLine, IntPtr processAttributes,
        IntPtr threadAttributes, bool inherit, uint flags, IntPtr environment, string directory,
        ref STARTUPINFO startup, out PROCESS_INFORMATION process);
    [DllImport("kernel32.dll", SetLastError = true)]
    static extern uint WaitForSingleObject(IntPtr handle, uint milliseconds);
    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool GetExitCodeProcess(IntPtr process, out int exitCode);
    [DllImport("kernel32.dll")]
    static extern bool CloseHandle(IntPtr handle);

    const uint TOKEN_ALL_ACCESS = 0xF01FF, MAXIMUM_ALLOWED = 0x02000000, CREATE_NO_WINDOW = 0x08000000;
    const int SecurityImpersonation = 2, TokenPrimary = 1, TokenSessionId = 12;

    public static int Run(int sessionId, string application, string commandLine, uint timeoutMs) {
        IntPtr token = IntPtr.Zero, copy = IntPtr.Zero;
        PROCESS_INFORMATION process = new PROCESS_INFORMATION();
        try {
            if (!OpenProcessToken(Process.GetCurrentProcess().Handle, TOKEN_ALL_ACCESS, out token)) throw new Win32Exception();
            if (!DuplicateTokenEx(token, MAXIMUM_ALLOWED, IntPtr.Zero, SecurityImpersonation, TokenPrimary, out copy)) throw new Win32Exception();
            if (!SetTokenInformation(copy, TokenSessionId, ref sessionId, sizeof(int))) throw new Win32Exception();
            STARTUPINFO startup = new STARTUPINFO();
            startup.cb = Marshal.SizeOf(typeof(STARTUPINFO));
            startup.desktop = @"winsta0\default";
            if (!CreateProcessAsUserW(copy, application, commandLine, IntPtr.Zero, IntPtr.Zero, false, CREATE_NO_WINDOW,
                IntPtr.Zero, null, ref startup, out process)) throw new Win32Exception();
            if (WaitForSingleObject(process.process, timeoutMs) != 0) throw new TimeoutException("Timed out waiting for: " + commandLine);
            int exitCode;
            if (!GetExitCodeProcess(process.process, out exitCode)) throw new Win32Exception();
            return exitCode;
        } finally {
            foreach (IntPtr handle in new[] { process.process, process.thread, copy, token })
                if (handle != IntPtr.Zero) CloseHandle(handle);
        }
    }
}
'@

# Only matches a copy that Logi Options+ installed: other Logitech apps can
# install Logi Plugin Service too.
function Get-PluginService {
    Get-ChildItem -Path $paths -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath } |
        Where-Object {
            $_.DisplayName -eq 'Logi Plugin Service' -and
            $_.Publisher -eq 'Logitech' -and
            $_.PSChildName -match '^\{[0-9A-Fa-f-]{36}\}$' -and
            $_.InstallSource -like "$env:ProgramData\LogiOptionsPlus\*"
        }
}

# Returns the session of a signed-in user, preferring this script's own.
# Session 0 is for services and never has a signed-in user.
function Get-UserSession {
    $sessions = @(Get-Process -Name explorer -ErrorAction SilentlyContinue |
        Where-Object { $_.SessionId -ne 0 } | ForEach-Object { $_.SessionId })
    $own = (Get-Process -Id $PID).SessionId
    if ($sessions -contains $own) { return $own }
    return $sessions | Select-Object -First 1
}

# True while msiexec is installing the Logi Options+ copy, or still removing it
# after an earlier run of this script timed out.
function Test-PluginServiceBusy {
    $patterns = @("*$env:ProgramData\LogiOptionsPlus\*\LogiPluginServiceInstaller.msi*")
    $patterns += @(Get-PluginService) | ForEach-Object { "*/x $($_.PSChildName)*" }
    $commandLines = @(Get-CimInstance Win32_Process -Filter "Name = 'msiexec.exe'" | ForEach-Object { $_.CommandLine })
    foreach ($pattern in $patterns) {
        if ($commandLines -like $pattern) { return $true }
    }
    return $false
}

function Remove-PluginService {
    # Logi Options+ installs it in the background, possibly during the uninstall.
    # Fleet stops scripts after 5 minutes by default, so these waits are short.
    $wait = [Diagnostics.Stopwatch]::StartNew()
    while (Test-PluginServiceBusy) {
        if ($wait.Elapsed.TotalSeconds -ge 60) {
            Throw "Logi Plugin Service is still being installed or removed. Try again when it finishes."
        }
        Start-Sleep -Seconds 2
    }

    $msiexec = "$env:SystemRoot\System32\msiexec.exe"
    foreach ($entry in @(Get-PluginService)) {
        $session = Get-UserSession
        if ($null -eq $session) {
            Throw "Logi Plugin Service can't be removed because no user is signed in to this host."
        }

        $msiArgs = "/x $($entry.PSChildName) /qn /norestart"
        Write-Host "Removing Logi Plugin Service $($entry.DisplayVersion): msiexec $msiArgs"
        if ($session -eq (Get-Process -Id $PID).SessionId) {
            $process = Start-Process -FilePath $msiexec -ArgumentList $msiArgs -PassThru
            $null = $process.Handle # Without this, ExitCode is empty.
            if (-not $process.WaitForExit(120000)) {
                Throw "Timed out waiting for: msiexec.exe $msiArgs"
            }
            $result = $process.ExitCode
        } else {
            Add-Type -TypeDefinition $sessionRunner
            $result = [FleetSessionRunner]::Run($session, $msiexec, "msiexec.exe $msiArgs", 120000)
        }
        Write-Host "Logi Plugin Service uninstall exit code: $result"
        # 1605 = already removed, 3010/1641 = removed, reboot required.
        if (@(0, 1605, 1641, 3010) -notcontains $result) {
            Throw "Logi Plugin Service uninstall failed with exit code $result."
        }
    }
}

try {

$pluginService = @(Get-PluginService)
if ($pluginService.Count -gt 0 -and $null -eq (Get-UserSession)) {
    Throw "Logi Plugin Service can only be removed while a user is signed in to this host. Sign in and try again."
}

[array]$uninstallKeys = Get-ChildItem `
    -Path $paths `
    -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath }

$foundUninstaller = $false
foreach ($key in $uninstallKeys) {
    if ($key.DisplayName -like $softwareNameLike -and $key.Publisher -like "*Logitech*") {
        $foundUninstaller = $true
        $uninstallCommand = if ($key.QuietUninstallString) {
            $key.QuietUninstallString
        } else {
            $key.UninstallString
        }

        # Split the uninstall string into exe + args. Handle both quoted and
        # unquoted exe paths.
        $exePath = ""
        $existingArgs = ""
        if ($uninstallCommand -match '^\s*"([^"]+)"\s*(.*)$') {
            $exePath = $matches[1]
            $existingArgs = $matches[2].Trim()
        } elseif ($uninstallCommand -match '^\s*(\S+)\s*(.*)$') {
            $exePath = $matches[1]
            $existingArgs = $matches[2].Trim()
        } else {
            Throw "Could not parse uninstall string: $uninstallCommand"
        }

        if ($existingArgs -notmatch '/quiet' -and $existingArgs -notmatch '/qn') {
            $uninstallArgs = ("$existingArgs /quiet").Trim()
        } else {
            $uninstallArgs = $existingArgs
        }

        Write-Host "Uninstall command: $exePath"
        Write-Host "Uninstall args: $uninstallArgs"

        $processOptions = @{
            FilePath = $exePath
            PassThru = $true
            Wait = $true
        }

        if ($uninstallArgs -ne '') {
            $processOptions.ArgumentList = $uninstallArgs
        }

        $process = Start-Process @processOptions
        $exitCode = $process.ExitCode
        Write-Host "Uninstall exit code: $exitCode"
        break
    }
}

if (-not $foundUninstaller -and $pluginService.Count -eq 0) {
    Write-Host "Uninstall entry not found for $softwareNameLike"
    Exit 1
}

# Logitech's installer reports success with exit code 0 or -1978335226
# (per the winget manifest's InstallerSuccessCodes). msiexec also returns
# 3010/1641 on reboot-required success.
if ($exitCode -eq 0 -or $exitCode -eq -1978335226 -or $exitCode -eq 3010 -or $exitCode -eq 1641) {
    Remove-PluginService
    Exit 0
}

Exit $exitCode

} catch {
    Write-Host "Error: $_"
    Exit 1
}
