# How we built nine DEX dashboards without a server, a database, or a BI tool

*15 Fleet reports, a read-only API token, and a daily run in Claude Code or GitHub Actions. Here's how it works, and how to run it on your fleet.*

## Key takeaways

- **Nothing new to install.** The dashboards use data Fleet already collects, plus 15 reports you add once.
- **A routine, not a platform.** Once a day, a Claude Code routine runs Fleet's open scripts and publishes each dashboard as a private Claude artifact. A GitHub Actions workflow can run the same scripts instead.
- **Scripts compute every number.** Claude runs the scripts and publishes the pages, and it doesn't calculate, summarize, or write anything you see on a dashboard.
- **Read-only by design.** The routine uses an API-only user limited to five read endpoints, in a cloud environment that can reach only your Fleet server and three public release feeds.
- **Honest tradeoffs.** It's a daily snapshot, Fleet data passes through Claude, and you maintain it yourself, so weigh those before you set it up.
- **It's yours to build and change.** The reports, scripts, and setup guide are open in Fleet's repository, and the dashboards are plain Python and HTML.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Build your own</a>

For the last eleven days, this series has opened one dashboard a day: hardware, software, patching, AI tools, connectivity, energy, policies, and the data behind them, all from Fleet's own computers. A question we've heard more than once is some version of "what do I have to buy to get this?"

Nothing new. Here's how it's built.

## How it works

![How the DEX dashboards are built: Fleet, a read-only API token, a Claude Code routine or GitHub Actions workflow, and private dashboards](../website/assets/images/articles/12-days-of-dex-how-it-works-diagram-1280x560@2x.png)

Fleet already collects hardware details, software inventory, and policy results for every computer. You add 15 DEX reports that read a little more, such as battery health, Wi-Fi quality, and energy use, through Fleet's agent.

Once a day, a [Claude Code routine](https://code.claude.com/docs/en/routines) runs a set of Python scripts from Fleet's repository. They read your computers, their software, and the DEX reports through the Fleet API, then build the nine dashboards and the overview. Each dashboard keeps a small history file next to its page and adds a day on every run, which is how the trend charts and patch timing work even though Fleet's API returns only current state.

If you'd rather not use Claude, the same scripts run in a [GitHub Actions workflow](/guides/build-dex-dashboards-with-github-actions). It keeps the histories on a branch in your repository and publishes the pages with GitHub Pages. To keep them private, you need GitHub Enterprise Cloud, and the AI policy decisions on the AI governance dashboard don't save there.

## What Claude does, and doesn't

The scripts compute every number. Claude reads the saved settings, checks the code's hash, runs the scripts, and publishes the pages. It doesn't calculate, summarize, or write anything that appears on a dashboard, and the hash check means it runs only the code you approved.

That split is deliberate. Claude is good at running a process reliably and reporting when something fails. Plain code is better at arithmetic you need to trust. Bart Reardon, creator of swiftDialog, described how much easier this kind of work has become:

<div purpose="attribution-quote">

*Make me a dashboard that tells me this about that data. It is so easy to do that now.*

**Bart Reardon**

Creator of swiftDialog
</div>

## Locked down by default

The routine's access is narrow on purpose. It uses an API-only user that can call five read endpoints and nothing else. The token lives in a cloud environment that can reach only your Fleet server and three public release feeds: SOFA for Apple releases, Microsoft's Security Update Guide, and Fleet's update server. The feeds never see the token.

## The tradeoffs

These dashboards replace a business intelligence tool with a scheduled Claude session and a few scripts. That's a good trade for many teams, but it is a trade:

- **It's a snapshot, not live.** Each dashboard is only as fresh as its last run, and trends start the day you set it up.
- **Fleet data passes through what runs it.** With Claude, the routine handles every page and history file, host names included. With GitHub Actions, the histories live in your repository. Check that either fits your data-handling commitments.
- **Viewers see every fleet.** Anyone who can open a dashboard sees all the computers the API-only user can read.
- **It has a size limit.** The scripts are tested with a simulated fleet of 10,000 computers. Past that, use a data pipeline instead.
- **You maintain it.** The dashboards aren't part of Fleet. When the scripts change, you review the update and change the routine's hash yourself.

## Not a product, a pattern

That last point answers the question we hear most often: this isn't a new Fleet product or SKU. It's open scripts on top of Fleet Premium, and you can change them. They're plain Python and HTML with no dependencies, so you can ask Claude Code to add a chart or a whole dashboard, review the change, and ship it.

Brock Walters, platform architect at Treeline, explained why that openness matters at Fleet's Virtual Summit:

<div purpose="attribution-quote">

*Fleet's code base is entirely open. You wouldn't be able to do that kind of exhaustive checking with any other solution like this that I know of.*

**Brock Walters**

Platform Architect, Treeline
</div>

## What you need

- Fleet Premium 4.85.0 or later, and 4.93.0 or later above 1,000 computers.
- A Claude account that can use Claude Code routines, cloud environments, and artifacts, plus Claude Code on your computer for the one-time setup. Or, for the GitHub Actions version, a private repository in a GitHub Enterprise Cloud organization.
- fleetd 1.59.0 or later for AI governance, and 1.64.0 or later for agent usage.

Add the reports, create the API-only user and the cloud environment, then create the routine. The reports need a few hours to collect data before the first run, and the trend charts fill in from there.

## Dashboards for leadership, live answers for admins

The dashboards are a daily snapshot for leadership and support teams. Admins working a problem need the answer now, in the tools they already use. Fleet's MCP server lets an AI tool query Fleet directly, so you can ask "Which Macs haven't checked in for a week?" in Teams or Slack and get an answer from live data. Start with [Set up Claude in Slack and Microsoft Teams](/guides/claude-in-slack-and-teams), or [connect your own AI tool](/guides/connect-your-ai-tool-to-fleet).

## Twelve days, one pattern

Every dashboard in this series answered a question IT leaders get asked about their computers, using data Fleet already had. The pattern is the real gift: your data, a little code, and a routine that keeps it current. Start with the guide, and catch up on any day you missed in the [series hub](/articles/dex-overview-one-page-for-every-computer).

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
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** How we built nine DEX dashboards without a server, a database, or a BI tool (this article)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) walks through every step. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Read the code:** the reports and scripts are in [`docs/solutions/dex-dashboards`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/dex-dashboards) in Fleet's repository.
- **Get a demo:** [Talk to us](/contact) about what Fleet can show you about your own computers.

*This is the last day of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Thanks for following along.*

<meta name="articleTitle" value="How we built nine DEX dashboards without a server, a database, or a BI tool">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-22">
<meta name="category" value="articles">
<meta name="description" value="Day 12 of 12 days of DEXmas: how a Claude Code routine, 15 Fleet reports, and a read-only token build nine DEX dashboards, and how to build your own.">
