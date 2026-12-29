# Find the computers that went quiet and the Macs stuck on bad Wi-Fi

*A computer that stopped checking in can't be patched. A person on bad Wi-Fi doesn't file a ticket. They just have a slow day.*

## Key takeaways

- **Find every computer that went quiet.** The Connectivity dashboard covers every computer Fleet knows about, including ones that stopped checking in long ago, so you can find them or retire them.
- **See Wi-Fi the way people feel it.** Macs report signal strength every 10 minutes, sorted from excellent to unusable.
- **Noise matters as much as signal.** A strong signal with too much background noise is still a bad connection, and the dashboard shows both.
- **Know how traffic leaves each Mac.** It shows whether the default route runs through a VPN tunnel, goes direct, or has nowhere to go.
- **Catch the problems nobody reports.** On Fleet's own computers, 6 Macs were on weak Wi-Fi most days, the kind of problem that rarely turns into a ticket.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Find your quiet computers</a>

Most connectivity problems never reach IT. People blame the app, the video call, or the day, and move on. Meanwhile a laptop that hasn't checked in for three weeks is missing every update you've shipped since.

Fleet already collects when each computer last checked in, and can read the Wi-Fi conditions. The Connectivity dashboard puts both in one place.

## The tickets nobody files

At Fleet's Virtual Summit, Dave Hannigan, former CISO of Nubank, described the three questions behind every device decision:

<div purpose="attribution-quote">

*Security, usability, and availability: those are the three lenses you look at every decision you're making through.*

**Dave Hannigan**

Former CISO, Nubank
</div>

Connectivity touches all three. A computer that can't reach Fleet can't be secured, and one on a bad connection isn't usable. This dashboard covers availability and usability: who's reachable, and who's struggling.

## Computers that went quiet

Every computer has a last check-in time: the last time its agent talked to Fleet. The dashboard sorts every computer by it, from within the last hour to more than 30 days ago.

<!-- Numbers and screenshots come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. -->
![Last check-in for Fleet's work computers](../website/assets/images/articles/12-days-of-dex-connectivity-last-check-in-557x459@2x.png)

On Fleet's own work computers, 71 of 84 had reported within 24 hours, and 3 hadn't checked in for 7 days or more. Some of those are laptops in a drawer. Some are computers that should be retired from Fleet altogether. Either way, they're the first place to look before the next patch goes out.

## Wi-Fi on every Mac

On macOS, a DEX report reads Wi-Fi conditions every 10 minutes. The dashboard grades signal strength the way network engineers do: excellent at -50 dBm or better, good to -65, fair to -75, poor to -85, and unusable below that.

![Wi-Fi signal across Fleet's work Macs](../website/assets/images/articles/12-days-of-dex-connectivity-wi-fi-signal-557x459@2x.png)

Signal strength is only half the story. Signal-to-noise is the signal minus the background noise, and under 15 dB the connection is degraded even when the bars look full. The dashboard also shows the band, since 2.4 GHz is slower and more crowded than 5 or 6 GHz.

A Mac counts as having weak Wi-Fi when its signal is fair or worse, and "most days" when that's true on 3 or more of the last 7 days with a reading. That's the difference between one bad afternoon in a coffee shop and a desk that sits in a dead zone.

## Network path

The dashboard also shows how each Mac's traffic leaves: through a VPN tunnel, directly over its primary interface, or nowhere at all.

![Network path: VPN tunnel, direct, or disconnected](../website/assets/images/articles/12-days-of-dex-connectivity-network-path-557x459@2x.png)

That's useful for more than troubleshooting. If your security model depends on a VPN, this is a daily check on how many Macs are actually using it.

## What's covered

Check-ins cover every computer on macOS, Windows, and Linux. Wi-Fi and network path are macOS only for now. Macs on Ethernet, and Macs that withhold Wi-Fi details from location services, don't count as on Wi-Fi, and recent macOS versions may report the band as "unknown" for the same reason.

## Fix the connection before the complaint

The best connectivity fix is the one that happens before someone gives up and works from their phone. A daily list of quiet computers and weak connections turns a vague "the internet's slow" into a short list of desks, devices, and access points to check.

The dashboard is the daily list. When a ticket does come in, ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which Macs haven't checked in for a week?", or open the computer in Fleet to see when it last checked in.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
- **Day 4, Dec 10:** [How many days does an update take to reach every computer?](/articles/how-long-patches-take-to-land)
- **Day 5, Dec 11:** [Every AI tool, MCP server, and risky setting on your computers](/articles/ai-tools-mcp-servers-and-risky-settings)
- **Day 6, Dec 14:** [Which coding agents your teams use, which models they run, and what's allowed](/articles/coding-agents-models-and-ai-policy)
- **Day 7, Dec 15:** Find the computers that went quiet and the Macs stuck on bad Wi-Fi (this article)
- **Day 8, Dec 16:** [How much energy your computers use, and why they won't sleep](/articles/computer-energy-use-and-sleep-settings)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up Connectivity and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about what Fleet's agent can tell you about every computer.

*This is day 7 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Next: how much energy your computers use, and why they won't sleep.*

<meta name="articleTitle" value="Find the computers that went quiet and the Macs stuck on bad Wi-Fi">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-15">
<meta name="category" value="articles">
<meta name="description" value="Day 7 of 12 days of DEXmas: find computers that stopped checking in to Fleet, and see Wi-Fi signal, noise, and network path on every Mac.">
