# One page that shows how every computer is doing

*Fleet already knows the answers. Put them on one page, rebuild it every morning, and the questions about your computers get easier.*

## Key takeaways

- **Answer "how are our computers doing?" at a glance.** The DEX overview sums up nine digital employee experience (DEX) dashboards on one page, each with today's number and a 30-day trend.
- **Nothing new to install.** The dashboards use data Fleet already collects, plus 15 reports you add once.
- **The page rebuilds itself every day.** A Claude Code routine or a GitHub Actions workflow reads the Fleet API with a read-only token and publishes the dashboards. There's no server, database, or BI tool to run.
- **One view across every platform.** Each dashboard covers macOS, Windows, and Linux, with a toggle to show one platform at a time.
- **We ran it on our own computers first.** Every number in this series comes from Fleet's own computers.
- **Twelve days, one question each.** Over the next 11 weekdays, each article opens one dashboard and shows what it found.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">See how it's built</a>

Ask an IT team how its computers are doing and you'll usually get a pause, then a stack of exports. Hardware age lives in one place, patch status in another, and nobody can say which apps people actually open.

Fleet can already collect these answers from all of your devices. This series puts them where people can see them.

## What it's like to work here starts with the computer

Digital employee experience is a simple idea with an awkward name: the computer someone works on every day shapes how that day goes. A slow laptop, a patch that never lands, or Wi-Fi that drops during every call adds up to a poor user experience, even if nobody files a ticket about it.

At Fleet's Virtual Summit, Cisco CIO Fletcher Previn put it this way:

<div purpose="attribution-quote">

*The shortest path to engaging people is what's in their hand or what's on the desk. Those kinds of quality-of-life issues are what answer the question: what is it like to work here?*

**Fletcher Previn**

CIO, Cisco
</div>

That question deserves a better answer than a pause and a stack of exports.

## Nine questions, one page

Fleet already has the data. What we're working out is the best way to show it to each audience: dashboards for leadership and support teams, and real-time answers for admins who need to act fast and want to keep working in the tools their team already uses. This series explores what those dashboards could look like.

The DEX overview gives each dashboard one card, with today's key number and the last 30 days underneath. Each card opens the dashboard and the computers behind the number.

![The DEX overview's summary for Fleet's work computers](../website/assets/images/articles/12-days-of-dex-overview-summary-1314x447@2x.png)

![Overview cards for Patch velocity, Software usage, and Sustainability, each with a 30-day trend](../website/assets/images/articles/12-days-of-dex-overview-cards-1322x579@2x.png)

Each card answers one question:

- **Hardware lifecycle:** which computers to replace, repair, or leave alone.
- **Software usage:** which installed apps nobody opens.
- **Patch velocity:** how fast new versions reach every computer.
- **AI governance:** which AI tools people use, which coding agents and models, and which settings put data at risk.
- **Connectivity:** which computers stopped checking in, and which Macs have weak Wi-Fi.
- **Sustainability:** how much energy computers use, which never sleep, and which batteries need service.
- **Policies:** which Fleet policies computers pass and fail, today or on any day in the past year.
- **Analytics:** whether the data behind all of this is complete and fresh.
- **Experience score:** one score from 0 to 100 for each computer, built from the other dashboards.

<!-- Numbers and screenshots both come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. Over-time charts are captured with All fleets selected, because the Dec 3 to 6 history recorded every computer as Unassigned and the Workstations view has gaps on those days. -->
On Fleet's own work computers, the overview showed 12 computers that need hardware action and 3 that hadn't checked in for more than a week. Neither number needed a spreadsheet.

## Built from data Fleet already has

Once a day, a [Claude Code routine](https://code.claude.com/docs/en/routines) runs a set of [Python scripts from Fleet's repository](https://github.com/fleetdm/fleet/tree/main/docs/solutions/dex-dashboards). They read your computers, their software, and the 15 DEX reports through the Fleet API, then publish each dashboard as a private Claude artifact. If you'd rather not use Claude, the same scripts run in a [GitHub Actions workflow](/guides/build-dex-dashboards-with-github-actions) that publishes the pages with GitHub Pages.

A few design choices keep it trustworthy:

- **Read-only access.** The routine uses an API-only user limited to five read endpoints.
- **Scripts compute every number.** Claude runs the scripts and publishes the pages. It doesn't calculate, summarize, or write anything that appears on a dashboard.
- **History builds up over time.** Fleet's API returns current state, so each dashboard keeps a small history file and adds a day on every run. Trend charts start the day you set it up.

These dashboards aren't part of Fleet. You set them up from the [Claude guide](/guides/build-dex-dashboards-with-fleet-and-claude) or the [GitHub Actions guide](/guides/build-dex-dashboards-with-github-actions) and maintain them yourself, on Fleet Premium 4.85.0 or later.

## Dashboards for leadership, live answers for admins

A dashboard is a good fit for a regular look: a page leadership can open, or one the help desk keeps up while they work. It's a snapshot from this morning's run.

When you're working a problem, you want the answer now, in the place you're already working:

- **Ask in Slack or Teams.** Fleet's MCP server lets an AI tool query Fleet directly. Ask "Which Macs haven't checked in for a week?" in a channel and get an answer from Fleet's live data. Start with [Set up Claude in Slack and Microsoft Teams](/guides/claude-in-slack-and-teams), or [connect your own AI tool](/guides/connect-your-ai-tool-to-fleet).
- **Look in Fleet.** Host details, software inventory, policies, and reports all show current results in Fleet itself.

## We ran it on our own computers first

Every screenshot in this series comes from Fleet's own computers, mostly the Macs, Windows PCs, and Linux laptops our team uses every day. Some of what we found was reassuring. Some of it gave us a to-do list.

That's the point. A dashboard that only shows good news isn't telling you much.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** One page that shows how every computer is doing (this article)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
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

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) walks through the reports, the API-only user, and the routine. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about what Fleet can show you about your own computers.


<meta name="articleTitle" value="One page that shows how every computer is doing">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-07">
<meta name="category" value="articles">
<meta name="description" value="Day 1 of 12 days of DEXmas: one page, built from Fleet data, that sums up hardware, software, patching, AI tools, connectivity, energy, and policies.">
