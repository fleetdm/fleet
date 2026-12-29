# Find the software seats nobody opens before your next renewal

*Your renewal quote counts licenses. Fleet counts installs and opens.*

## Key takeaways

- **Walk into renewal with a list, not a hunch.** The Software usage dashboard groups every app by how many of its seats sit unopened, so each renewal starts with evidence.
- **An install is not a user.** On Fleet's own work computers, 42% of installed app seats haven't been opened in 90 days.
- **It reads real usage on every platform.** macOS records when each app was last opened, Windows keeps a record of recently run programs, and Linux shows when common desktop apps were last used.
- **The list knows what isn't a seat.** Tools IT deploys everywhere, helpers, updaters, and web shortcuts are listed separately and left out of the totals.
- **Three groups, three conversations.** Mostly idle apps are candidates to remove, half-used apps get right-sized at renewal, and the rest are healthy.
- **Reassign before you buy.** When someone asks for a new license, check for an idle seat you already pay for first.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Find your idle seats</a>

Most software renewals start with a number from the vendor: how many seats you have. Almost none start with how many of those seats anyone opened last quarter.

Fleet already collects every app installed on every computer, and when each one was last opened. This dashboard puts the two side by side.

## An install is not a user

Software gets installed for good reasons. Someone needed it for a project, a new hire got the standard bundle, or a team trialed a tool and moved on. The install stays, and so does the seat on next year's invoice.

At Fleet's Virtual Summit, Dave Hannigan, former CISO of Nubank, described the habit that fixes this:

<div purpose="attribution-quote">

*You have to really challenge every renewal that comes up. Are you using this tool? You'll find a lot of money that can fund the new things.*

**Dave Hannigan**

Former CISO, Nubank
</div>

<!-- Numbers and screenshots both come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. -->
On Fleet's own work computers, 777 of 1,830 installed app seats hadn't been opened in 90 days. That's 42% of what we'd be paying for if every one of those apps were licensed per seat.

![Idle seats by vendor on Fleet's work computers](../website/assets/images/articles/12-days-of-dex-software-usage-idle-seats-by-vendor-746x528@2x.png)

## How "opened" is measured

The dashboard counts one seat per computer that has an app installed, and calls a seat idle when the app hasn't been opened in 90 days or has no open on record. Each platform reports that differently:

- **macOS:** the last-opened time macOS keeps for top-level apps in `/Applications`. Apple's own apps and apps nested inside other apps are left out.
- **Windows:** Windows' record of recently run programs (prefetch), matched to each program's install folder. Windows' own components are left out, and so are Microsoft apps other than its licensed products, such as Microsoft 365, Teams, and Visual Studio.
- **Linux:** most packages are part of the OS, so only common desktop apps count, such as Chrome, Firefox, VS Code, Slack, Zoom, and 1Password.

Only computers that checked in recently are counted, since a laptop that's been in a drawer for a month would make every app on it look idle. Virtual machines and cloud servers are left out too.

There are honest limits. Apps that only run in the background or start from a command line may show no open, and Windows keeps a limited number of prefetch records, so a program not run in a long time can drop off. Treat the list as a starting point for a conversation, not an automatic uninstall.

## The reclaim list

Below the charts, the reclaim list groups every app by how much of it sits unused:

- **80% or more idle:** remove it or unassign it.
- **40 to 79% idle:** right-size at renewal.
- **Under 40% idle:** healthy.

Apps are grouped by vendor, from the bundle identifier on macOS and the publisher on Windows, so you can see everything you buy from one company in one place. Click a vendor to filter the list.

![How long idle seats have gone unopened](../website/assets/images/articles/12-days-of-dex-software-usage-idle-duration-746x528@2x.png)

The dashboard also keeps tools IT deploys everywhere, such as Fleet Desktop, Nudge, Santa, and Okta Verify, out of the totals. Nobody "opens" a security agent, and counting it would bury the real signal.

## Take it to the renewal meeting

The reclaim list is built for the meeting where seat counts get decided. Instead of asking a vendor for usage data, you bring your own, per app, per vendor, across macOS, Windows, and Linux.

Check it before you buy more seats, too. When a team asks for new licenses, the reclaim list shows whether you already pay for idle seats of that app. Reassign those first, then buy only what's left.

It's also useful outside renewals. Adam Anklewicz, who manages IT systems engineering at Thumbtack, described why usage data matters to an engineering org:

<div purpose="attribution-quote">

*We're an engineering org. So we need to understand how our end users are using their Macs.*

**Adam Anklewicz**

Manager, IT Systems Engineering, Thumbtack
</div>

Knowing which tools people actually reach for tells you what to standardize, what to support better, and what nobody will miss.

The dashboard is for the renewal meeting. When you need an answer about one app right now, ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which computers have Figma installed?" Then open a computer in Fleet to see when each app on it was last opened.

## The cheapest seat is the one you don't renew

Software spend rarely gets cut in one big decision. It gets trimmed one renewal at a time, by whoever shows up with the best data. This dashboard makes sure that's you.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** Find the software seats nobody opens before your next renewal (this article)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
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

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up Software usage and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about what Fleet's software inventory can show you.

*This is day 2 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Tomorrow: which laptops to replace, repair, or leave alone.*

<meta name="articleTitle" value="Find the software seats nobody opens before your next renewal">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-08">
<meta name="category" value="articles">
<meta name="description" value="Day 2 of 12 days of DEXmas: see which installed apps nobody opens across macOS, Windows, and Linux, and bring a reclaim list to your next renewal.">
