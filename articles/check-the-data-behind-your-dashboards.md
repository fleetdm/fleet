# Before you trust a dashboard, check the data behind it

*Every number in this series comes from a report. Here's how to see which computers are missing from it.*

## Key takeaways

- **Every number has a source you can check.** The Analytics dashboard lists each data source behind the DEX dashboards and how fresh it is.
- **Fresh or stale, computer by computer.** You can see exactly which computers haven't reported a source recently, instead of trusting an average.
- **Security posture across all three platforms.** Disk encryption and each platform's core protections sit side by side for macOS, Windows, and Linux.
- **Spot outdated agents and overdue restarts.** Computers running an old Fleet agent, or up for days without a restart, are easy to find.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Check your data coverage</a>

Over the last nine days, this series has shown a lot of numbers. Every one of them depends on computers reporting the right data, on time. A dashboard built on stale or partial data still looks confident. It's just wrong.

The Analytics dashboard is the one that checks the others.

## A dashboard is only as good as its inputs

Nick Fohs, senior manager of enterprise security at Reddit, described the foundation at Fleet's Virtual Summit:

<div purpose="attribution-quote">

*Just getting the telemetry in place and figuring out what happened or what's going on.*

**Nick Fohs**

Senior Manager, Enterprise Security, Reddit
</div>

That's the job here: confirm the telemetry is in place before anyone acts on what it says.

## Coverage by area

The top of the dashboard rolls every source into five areas: hardware and health, software, network, security, and Fleet's agent. Each shows the share of fresh readings across its sources and the computers that should report them.

<!-- Numbers and screenshots come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. Over-time charts are captured with All fleets selected, because the Dec 3 to 6 history recorded every computer as Unassigned and the Workstations view has gaps on those days. -->
![Coverage by area on Fleet's work computers](../website/assets/images/articles/12-days-of-dex-analytics-coverage-by-area-1354x382@2x.png)

On Fleet's own work computers, every area was at 97% or better.

## Fresh or stale, computer by computer

A source is fresh on a computer when it reported recently. Fleet's own data, such as check-ins, host details, software inventory, and policies, exists on every computer. Each DEX report counts only for the platforms it runs on, and only once it's added to Fleet. A computer that's been offline counts only against check-in, since nothing else can be fresh while it's away.

![Computers with every data source fresh, over time](../website/assets/images/articles/12-days-of-dex-analytics-every-source-fresh-746x504@2x.png)

For our work computers, 76 of 82 had every source fresh. The data sources table lists the rest, so you can see which report is missing on which computer.

## When a report hits its limit

Before Fleet 4.93.0, a report keeps at most 1,000 rows. On a large fleet, that quietly leaves computers out. The dashboard marks any clipped report, which is your cue to upgrade before trusting the numbers built on it.

## Security posture

While it's checking data, the dashboard shows the security posture that data describes. Disk encryption comes from Fleet: FileVault, BitLocker, or LUKS. The rest comes from a DEX report on macOS and from the Windows Security Center, Secure Boot, and TPM reports on Windows.

![Security posture for macOS, Windows, and Linux](../website/assets/images/articles/12-days-of-dex-analytics-security-posture-1354x519@2x.png)

On our work computers, disk encryption was on for 79 of the 80 that reported it.

## Agents and restarts

The last section compares each computer's Fleet agent to the newest version on the stable channel of Fleet's update server. If the update server can't be reached, it uses the highest version at least two computers run, so a single test build doesn't set the bar. It also flags computers that have gone days without a restart, which usually means updates are waiting.

The dashboard checks the whole fleet each day. When you need to know about one computer now, ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which computers are running an old version of fleetd?", or open the computer in Fleet to see its agent version and last check-in.

## Trust, then act

Every other dashboard in this series asks you to make a decision. This one tells you whether the data behind that decision is complete. It's the page to open first, and the reason to believe the rest.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
- **Day 4, Dec 10:** [How many days does an update take to reach every computer?](/articles/how-long-patches-take-to-land)
- **Day 5, Dec 11:** [Every AI tool, MCP server, and risky setting on your computers](/articles/ai-tools-mcp-servers-and-risky-settings)
- **Day 6, Dec 14:** [Which coding agents your teams use, which models they run, and what's allowed](/articles/coding-agents-models-and-ai-policy)
- **Day 7, Dec 15:** [Find the computers that went quiet and the Macs stuck on bad Wi-Fi](/articles/quiet-computers-and-bad-wifi)
- **Day 8, Dec 16:** [How much energy your computers use, and why they won't sleep](/articles/computer-energy-use-and-sleep-settings)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** Before you trust a dashboard, check the data behind it (this article)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up Analytics and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about the data Fleet collects across macOS, Windows, and Linux.

*This is day 10 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Next: from a number on a dashboard to a fix in Fleet.*

<meta name="articleTitle" value="Before you trust a dashboard, check the data behind it">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-18">
<meta name="category" value="articles">
<meta name="description" value="Day 10 of 12 days of DEXmas: check data freshness behind every DEX dashboard, find clipped reports, and see security posture and Fleet agent versions.">
