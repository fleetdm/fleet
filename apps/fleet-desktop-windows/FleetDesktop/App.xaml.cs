using System;
using System.Diagnostics;
using System.Diagnostics.CodeAnalysis;
using System.Windows;

namespace FleetDesktop;

/// <summary>
/// WPF application entry. Mirrors the macOS FleetDesktopMain + AppDelegate:
/// - Routes subcommands (<c>notify</c>, <c>help</c>) before any GUI state exists.
/// - Enforces a single GUI instance (mutex + named pipe to forward fleet:// URLs).
/// - Starts <see cref="FleetService"/>, which owns config, token rotation, and the browser window.
/// </summary>
[SuppressMessage("Design", "CA1001", Justification = "WPF owns the Application's lifetime; OnExit disposes both fields.")]
public partial class App : Application
{
    private SingleInstance? _singleInstance;
    private FleetService? _fleetService;

    protected override void OnStartup(StartupEventArgs e)
    {
        base.OnStartup(e);

        // Dispatched before the single-instance guard is installed, so a subcommand never touches the mutex, the fleet:// pipe or
        // FleetService.
        switch (Cli.RouteArgs(e.Args))
        {
            case Cli.Route.Usage usage:
                Cli.Emit(usage.Text, toStderr: usage.Code != 0);
                Environment.Exit(usage.Code);
                return;

            case Cli.Route.Notify notify:
                if (notify.Options.IsDetachedChild)
                {
                    // Creates the toast and returns; the dispatcher loop drives it.
                    NotifyCommand.RunChild(notify.Options);
                }
                else
                {
                    NotifyCommand.RunParent(notify.Options); // never returns
                }
                return;

            case Cli.Route.RunGui gui:
                StartGui(gui.FleetUrl);
                return;
        }
    }

    private void StartGui(string? initialUrl)
    {
        // Session 0 has no visible desktop (a Fleet script runs there as SYSTEM). A window nobody can see would never be closed, and an
        // error dialog would block forever.
        if (Process.GetCurrentProcess().SessionId == 0)
        {
            Cli.Emit("Fleet Desktop can't open a window in session 0. Run it as the signed-in user, " +
                     "or use the notify subcommand.", toStderr: true);
            Shutdown(1);
            return;
        }

        // v2: the pipe name gained a per-user SID suffix and the protocol gained the "reopen" message. Versioning the channel name keeps a
        // leftover pre-upgrade instance from owning the mutex while newer binaries forward messages to a pipe nobody is listening on.
        _singleInstance = new SingleInstance("FleetDesktop.Singleton.v2");
        // Subscribed before AcquireOrForward starts the pipe server, so a message that arrives at once isn't dropped.
        _singleInstance.OnMessageReceived += message =>
        {
            // Forwarded from a second-instance launch — dispatch on the UI thread.
            Dispatcher.BeginInvoke(() =>
            {
                if (message == SingleInstance.ReopenMessage)
                {
                    // Plain relaunch (Start Menu, taskbar) with no URL: show the window.
                    _fleetService?.ShowWindow();
                }
                else
                {
                    _fleetService?.HandleFleetUrl(message);
                }
            });
        };

        if (!_singleInstance.AcquireOrForward(initialUrl))
        {
            // Another instance is running; we've forwarded the URL (or a reopen request) to it. Exit quietly.
            Shutdown(0);
            return;
        }

        _fleetService = new FleetService();
        _fleetService.Run(initialUrl);
    }

    protected override void OnExit(ExitEventArgs e)
    {
        _fleetService?.Dispose();
        _singleInstance?.Dispose();
        base.OnExit(e);
    }
}
