# How much energy your computers use, and why they won't sleep

*The lowest-carbon laptop is usually the one you already own. Keep it healthy, and let it sleep when nobody's using it.*

## Key takeaways

- **Measured energy, not spec-sheet guesses.** Apple silicon Macs keep a running total of the energy they use, and the Sustainability dashboard turns it into kWh per day.
- **A carbon number you can explain.** Carbon is kWh times the grid intensity of each computer's country.
- **See what keeps computers awake.** The dashboard shows which settings and which apps stop computers from sleeping.
- **Fix sleep settings in a few clicks.** Pick the timeouts you want and copy a ready-made configuration profile or script into Fleet.
- **Repair batteries instead of replacing laptops.** Battery health shows which laptops need a new battery, not a new computer.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Measure your fleet's energy</a>

Sustainability reports for IT usually start with a spreadsheet: device counts times a published power figure. It's a reasonable guess, but it's still a guess, and it can't tell you which computers to change.

Fleet's agent already collects what the computers actually report. The Sustainability dashboard shows that data, then gives you the settings to act on it.

## Measured, not modeled

Apple silicon Macs keep a running total of the energy the whole system has used since boot. A DEX report reads it every hour, and each refresh turns the difference since the last reading into kWh, spread over the days it covers.

<!-- Numbers and screenshots come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. Over-time charts are captured with All fleets selected, because the Dec 3 to 6 history recorded every computer as Unassigned and the Workstations view has gaps on those days. -->
![Energy used per day across Fleet's Macs](../website/assets/images/articles/12-days-of-dex-sustainability-energy-per-day-746x504@2x.png)

On Fleet's own work Macs, that came to 45.6 kWh over the last 7 days. Windows and Linux don't keep an energy total a query can read, so the dashboard shows what they do report: Windows laptops' battery draw while unplugged, and package power on Linux computers with AMD APUs.

## A carbon number you can explain

Carbon is kWh times the carbon intensity of electricity in each computer's country, from Fleet's GeoIP lookup. It uses national averages, not the time of day or the local grid, and the dashboard says so. For our work Macs, the estimate came to about 18 kg over the same week.

## What keeps computers awake

The easiest energy savings come from computers that never sleep. On Fleet's own work computers, 18 had sleep turned off entirely. The dashboard shows the settings behind that, by platform.

![Settings that keep computers awake, by platform](../website/assets/images/articles/12-days-of-dex-sustainability-sleep-settings-746x642@2x.png)

It also shows which apps are holding computers awake. On our Macs, the most common were Claude and caffeinate, the command-line tool people use to keep a Mac awake on purpose, followed by Zoom.

![Apps keeping Fleet's Macs awake](../website/assets/images/articles/12-days-of-dex-sustainability-kept-awake-746x642@2x.png)

## Fix sleep settings in a few clicks

Seeing the problem is the easy part. The "Fix sleep settings" panel lets you pick timeouts in minutes, then copy a macOS configuration profile, a Windows profile, or a Linux script for GNOME. Add it in Fleet, test it on one computer, then roll it out.

John Marcante, US CIO at Deloitte, summed up what most IT leaders want from any new tool: "Find me a solution that pays for itself." Sleep settings are one of the rare changes that save energy and money from the first night.

## Repair the battery, not the computer

Making a new computer is where most of its lifetime carbon comes from. That's why the dashboard tracks battery health: a laptop with a worn battery and a healthy CPU needs a repair, not a replacement.

![Battery condition across Fleet's laptops](../website/assets/images/articles/12-days-of-dex-sustainability-battery-condition-746x568@2x.png)

A battery needs service when it's under 80% of its design capacity or past 1,000 cycles, and counts as worn from 80% to 89%. Of the 77 Mac laptops in our snapshot, 59 were normal, 15 were worn, and 3 needed service.

The dashboard tracks the trend. When someone reports a laptop that dies by lunch, ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which laptops have a battery that needs service?", or open the computer in Fleet to see its battery health and cycle count.

## Small settings, real savings

Sustainability doesn't have to start with a big program. It can start with a list of computers that never sleep, a profile that fixes them, and a short list of batteries to replace before anyone orders a new laptop.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
- **Day 4, Dec 10:** [How many days does an update take to reach every computer?](/articles/how-long-patches-take-to-land)
- **Day 5, Dec 11:** [Every AI tool, MCP server, and risky setting on your computers](/articles/ai-tools-mcp-servers-and-risky-settings)
- **Day 6, Dec 14:** [Which coding agents your teams use, which models they run, and what's allowed](/articles/coding-agents-models-and-ai-policy)
- **Day 7, Dec 15:** [Find the computers that went quiet and the Macs stuck on bad Wi-Fi](/articles/quiet-computers-and-bad-wifi)
- **Day 8, Dec 16:** How much energy your computers use, and why they won't sleep (this article)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up Sustainability and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about managing settings across macOS, Windows, and Linux.

*This is day 8 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Next: your policy pass rate on any past day.*

<meta name="articleTitle" value="How much energy your computers use, and why they won't sleep">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-16">
<meta name="category" value="articles">
<meta name="description" value="Day 8 of 12 days of DEXmas: measure energy on Apple silicon Macs, estimate carbon, find computers that never sleep, and fix sleep settings with Fleet.">
