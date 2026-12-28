# Every AI tool, MCP server, and risky setting on your computers

*Shadow AI isn't one app. It's browser extensions, editor plugins, command-line agents, and config files nobody reviewed.*

## Key takeaways

- **See all of it, not just the apps you approved.** The AI governance dashboard inventories desktop apps, command-line agents, editor plugins, browser extensions, MCP servers, and agent instruction files on every computer.
- **MCP servers are the new integrations list.** On Fleet's own computers, AI tools connect to 79 MCP servers, each one a door to data or actions.
- **Risk shows up as settings, not software.** The dashboard flags configurations such as agents started with permission checks turned off and credentials stored in MCP config files.
- **Visibility without surveillance.** It never shows command lines, launch arguments, environment values, or usernames, and file paths start at `~`.
- **Start with visibility, then decide.** Knowing what's there comes before any policy, and the next article covers the policy side.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">See what AI runs on your computers</a>

Most AI policies start with a list of approved apps. That list made sense when AI meant a chat window in a browser. Today it's a command-line agent with write access to a repository, an editor plugin with a model picker, and a config file that connects both to a production database.

Fleet's agent can already collect all of it. The AI governance dashboard shows what it finds.

## Shadow AI is a config problem

At Fleet's Virtual Summit, John Marcante, US CIO at Deloitte, shared a number that should worry anyone responsible for endpoints:

<div purpose="attribution-quote">

*Only one out of five has any kind of governance over agentic AI. That should alarm us.*

**John Marcante**

US CIO, Deloitte
</div>

Part of the problem is that AI tools don't look like traditional software. They arrive as extensions, plugins, and packages, and their most important behavior lives in config files that no software inventory was built to read.

## What Fleet's agent finds

The dashboard reads fleetd's `ai_tools` table every hour on macOS, Windows, and Linux. It needs fleetd 1.59.0 or later, and it finds:

- AI desktop apps and command-line agents
- Editor plugins and browser extensions
- MCP servers, from each tool's config and from running processes
- Live connections to AI services
- Agent instruction files, such as `AGENTS.md` and `CLAUDE.md`

![How AI tools run: browser extensions, desktop apps, terminals, MCP configs, and editors](../website/assets/images/articles/12-days-of-dex-ai-governance-how-ai-tools-run-557x662@2x.png)

A product counts once per computer, however many ways it's installed. It counts as active when the report saw it running or connected, when Fleet's software inventory shows its app was opened, or when its coding agent ran a session there.

<!-- Numbers and screenshots both come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. -->
On Fleet's own computers, that added up to 33 distinct AI products.

![Active computers by AI product on Fleet's computers](../website/assets/images/articles/12-days-of-dex-ai-governance-active-by-product-557x662@2x.png)

## MCP servers: what your AI tools can reach

MCP servers are how AI tools connect to data and take actions: a ticketing system, a code host, a database, a shell. Every one is an integration someone set up, usually without a review.

Mohammed Saqr, who manages infrastructure and platform engineering at Block, asked the question every IT team should be asking:

<div purpose="attribution-quote">

*Can the MDM really tell us what's being injected, what's being added?*

**Mohammed Saqr**

Manager of Infrastructure and Platform Engineering, Block
</div>

The dashboard answers it with a list of every MCP server your AI tools connect to, and how many computers use each one. On Fleet's own computers, that list has 79 entries.

## The settings worth a conversation

The risk findings come from the table's own risk flags, such as an agent started with an auto-approve flag or a credential stored in an MCP config. The dashboard assigns each a severity based on how much it exposes.

Jason Walton, VP of information security at Schrödinger, whose team runs Fleet, described how his team uses findings like these:

<div purpose="attribution-quote">

*We've used Fleet to chase down: hey, I see that you're running OpenCode. Can you explain to me your use case? Maybe it's valid. Maybe we need to bring that into our environment.*

**Jason Walton**

VP of Information Security, Schrödinger
</div>

That's the right tone. A finding is a reason to talk to someone, not a reason to block them. Some settings do deserve a firmer line, though. Asked about running agents with every permission check turned off, Walton was direct: "Do you understand the implications of YOLO mode? Don't use it."

## What the dashboard won't show

Visibility into AI tools shouldn't turn into visibility into what people type. The dashboard never shows command lines, launch arguments, environment values, or usernames. File paths start at `~`, so they don't include a username.

It does list, per computer, the AI tools, MCP servers, and instruction files it found. Before you share the dashboard, check that your organization's privacy commitments allow showing that to the people you share it with.

The dashboard is the regular view for security and leadership. When you need one answer now, such as "Which computers have Claude Code installed?", ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), or look it up in Fleet.

## Start with visibility, then decide

Akira Okamoto, director of IT infrastructure at Veeva Systems, gave the advice that applies here more than anywhere: "Start with the visibility, and then move on to the next steps."

You can't write a sensible AI policy for tools you can't see. This dashboard is the first step. The next article covers what comes after: which coding agents and models people use, and how to set and enforce a policy from the same page.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
- **Day 4, Dec 10:** [How many days does an update take to reach every computer?](/articles/how-long-patches-take-to-land)
- **Day 5, Dec 11:** Every AI tool, MCP server, and risky setting on your computers (this article)
- **Day 6, Dec 14:** [Which coding agents your teams use, which models they run, and what's allowed](/articles/coding-agents-models-and-ai-policy)
- **Day 7, Dec 15:** [Find the computers that went quiet and the Macs stuck on bad Wi-Fi](/articles/quiet-computers-and-bad-wifi)
- **Day 8, Dec 16:** [How much energy your computers use, and why they won't sleep](/articles/computer-energy-use-and-sleep-settings)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up AI governance and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about governing AI tools across macOS, Windows, and Linux.

*This is day 5 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Next: which coding agents your teams use, which models they run, and what's allowed.*

<meta name="articleTitle" value="Every AI tool, MCP server, and risky setting on your computers">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-11">
<meta name="category" value="articles">
<meta name="description" value="Day 5 of 12 days of DEXmas: inventory AI apps, agents, plugins, extensions, and MCP servers on each computer, and flag settings that put data at risk.">
