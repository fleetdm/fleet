# Replace, repair, or leave it alone: refresh laptops by evidence, not age

*A four-year-old laptop with a healthy battery isn't the problem. A two-year-old one straining for memory every day might be.*

## Key takeaways

- **Refresh by evidence, not purchase date.** The Hardware lifecycle dashboard sorts every computer into what to do next, based on how it's actually holding up.
- **Four signals decide the verdict.** CPU age, battery health, sustained memory strain, and Windows 10. If you track warranty dates, the dashboard shows what expires when.
- **Repair before you replace.** A newer computer with a worn battery gets a repair, not a new laptop, which saves budget.
- **One bad day doesn't count.** Memory strain has to show up across several days before it changes a verdict, so a single heavy afternoon won't put a laptop on the list.
- **A short list for budget season.** On Fleet's own work computers, 7 of 82 scored computers are refresh candidates and 5 more need a closer look.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Build your refresh shortlist</a>

Most refresh plans start with a spreadsheet of purchase dates and a rule: replace everything older than three or four years. It's simple, and it's wrong in both directions. It retires laptops that have years left in them and keeps ones that make someone's day worse right now.

Fleet already collects the CPU, battery condition, and OS on every computer. The Hardware lifecycle dashboard turns that into a verdict.

## Age is a weak signal

At Fleet's Virtual Summit, Mohammed Saqr, who manages infrastructure and platform engineering at Block, summed up why this matters:

<div purpose="attribution-quote">

*One thing I live and die by is lifecycle management.*

**Mohammed Saqr**

Manager of Infrastructure and Platform Engineering, Block
</div>

Lifecycle management is about getting the right computer to the right person at the right time, not about replacing on a calendar. John Marcante, US CIO at Deloitte and former global CIO of Vanguard, framed it the same way:

<div purpose="attribution-quote">

*We're not just managing devices. We're getting equipment in the hands of people at the right time, when they need it, the right equipment.*

**John Marcante**

US CIO, Deloitte
</div>

A purchase date tells you when a computer arrived. It doesn't tell you whether it's struggling.

## The signals behind each verdict

### Age

The verdict looks at the CPU, not the purchase date. An Apple silicon chip counts as old once it's three or more generations behind the newest one. Any other CPU counts as old four or more years after its release.

The dashboard also shows each computer's age, from the model year in a Mac's marketing name, such as "MacBook Pro (16-inch, 2021)," or from the CPU's release year on other computers.

### Battery

A battery needs service when Fleet reports "Service recommended," on macOS and Windows, or when a Mac's capacity drops under 60% of its design. Macs between 60% and 80% are flagged as degraded, a signal to watch rather than act on.

### Memory strain

On Macs, the dashboard watches how hard the computer leans on swap. A single heavy day isn't enough. Strain counts as sustained only when, over the last 30 days, at least five days are recorded and at least half of them, and at least three, were strained. That's the difference between someone who opened a huge file once and someone whose laptop can't keep up with their work.

### OS support and warranty

Windows 10 counts as a signal on its own. If you store warranty end dates in a [custom host vital](/guides/custom-host-vitals), the dashboard adds a warranty runway chart showing what expires when.

![Warranty runway, from an AppleCare expiration custom host vital](../website/assets/images/articles/12-days-of-dex-hardware-lifecycle-warranty-runway-557x586@2x.png)

## Six verdicts

Every computer that checked in during the last 30 days lands in one group:

- **Refresh:** an old CPU plus a battery that needs service, sustained memory strain, or Windows 10. Replacing it is the fix.
- **Repair:** a battery that needs service on a newer CPU. Book a repair, not a replacement.
- **Investigate:** sustained strain or Windows 10 on a newer CPU. The fix is the workload, the memory, or the OS, not the age.
- **Watch:** a signal showed up but isn't sustained yet.
- **Defer OK:** an older CPU with no signals. No action needed yet.
- **Healthy:** a newer CPU with no signals.

Computers that haven't checked in for 30 days are listed separately and aren't scored, since their data is stale. Virtual machines and cloud servers are left out too.

![Computers by age, colored by verdict](../website/assets/images/articles/12-days-of-dex-hardware-lifecycle-computers-by-age-557x586@2x.png)

## Bring the shortlist to budget planning

<!-- Numbers and screenshots both come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. -->
On Fleet's own work computers, 7 of the 82 scored computers came up as refresh candidates and 5 more as worth investigating. Everything else could wait.

That's a very different conversation from "replace a third of the fleet because it turned four." It's a list with a reason next to every name, which is exactly what a budget owner wants to see.

The shortlist is for budget planning. When a laptop comes up in a help desk ticket, ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which Macs have a battery that needs service?", or open the computer in Fleet to see its battery, CPU, and OS.

## Spend where it makes a difference

The best refresh budget goes to the people whose computers are actually holding them back. Evidence gets it there, and the laptops that are fine get to stay fine a while longer.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** Replace, repair, or leave it alone: refresh laptops by evidence, not age (this article)
- **Day 4, Dec 10:** [How many days does an update take to reach every computer?](/articles/how-long-patches-take-to-land)
- **Day 5, Dec 11:** [Every AI tool, MCP server, and risky setting on your computers](/articles/ai-tools-mcp-servers-and-risky-settings)
- **Day 6, Dec 14:** [Which coding agents your teams use, which models they run, and what's allowed](/articles/coding-agents-models-and-ai-policy)
- **Day 7, Dec 15:** [Find the computers that went quiet and the Macs stuck on bad Wi-Fi](/articles/quiet-computers-and-bad-wifi)
- **Day 8, Dec 16:** [How much energy your computers use, and why they won't sleep](/articles/computer-energy-use-and-sleep-settings)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up Hardware lifecycle and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about the hardware data Fleet collects across macOS, Windows, and Linux.

*This is day 3 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Tomorrow: how many days an update really takes to land.*

<meta name="articleTitle" value="Replace, repair, or leave it alone: refresh laptops by evidence, not age">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-09">
<meta name="category" value="articles">
<meta name="description" value="Day 3 of 12 days of DEXmas: sort computers into refresh, repair, investigate, watch, or defer by CPU age, battery, memory strain, and OS support.">
