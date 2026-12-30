# Which coding agents your teams use, which models they run, and what's allowed

*Usage, sign-ins, and an AI policy in one place, with a log of who decided what.*

## Key takeaways

- **See which agents people actually use.** The AI governance dashboard counts sessions and tokens for Claude Code, Codex, Gemini CLI, Copilot CLI, and Cursor, broken down by model.
- **Know whose account the work runs on.** It shows whether agents are signed in with a company account or a personal one, using only the email domain.
- **Totals, not people.** Only counts leave each computer, so you can govern AI use without watching what anyone types.
- **Write the policy where you see the data.** Pick a posture and mark every product and model as sanctioned, unreviewed, or restricted, right on the dashboard.
- **Enforce it with Fleet.** The dashboard turns your decisions into Fleet policies you can add to GitOps, and it logs who changed what and when.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Set your AI policy</a>

[Day 5](/articles/ai-tools-mcp-servers-and-risky-settings) covered what's installed: every AI app, extension, agent, and MCP server on your computers. That answers "what's out there?" It doesn't answer the questions that come next. Which of these tools do people rely on? Which models are doing the work? And what does the company actually allow?

The second half of the AI governance dashboard answers those, and lets you write the policy in the same place.

## Installed isn't the same as used

AI tools pile up fast. Dustin Davis, senior manager of IT platform engineering at Pinterest, described his fleet at Fleet's Virtual Summit:

<div purpose="attribution-quote">

*All of our devices at least have Claude Desktop, Claude Code, Codex, Cursor, and probably something else I'm missing.*

**Dustin Davis**

Senior Manager, IT Platform Engineering, Pinterest
</div>

<!-- Day 6 numbers and screenshots come from the Dec 7, 2026 snapshot of the AI governance dashboard (Workstations fleet), the same snapshot every other day uses. Agent usage needs fleetd 1.64.0 or later. Over-time charts are captured with All fleets selected, because the Dec 3 to 6 history recorded every computer as Unassigned and the Workstations view has gaps on those days. -->
On Fleet's own work computers, coding agents ran 1,777 sessions on 51 computers in the last 7 days. Claude Code accounted for 1,748 of them, Codex for 25, and Copilot CLI for 4. An inventory tells you what's installed. Usage tells you which tools matter.

The flip side is just as useful. Of the 65 work computers with Claude Code installed, 17 ran no sessions that week, and neither did 10 of the 14 with Codex. The dashboard calls those seats to reclaim, the same idea as [day 2](/articles/find-software-seats-nobody-opens), applied to AI.

![Installed, no sessions: coding agents on Fleet's work computers with no sessions in 7 days](../website/assets/images/articles/12-days-of-dex-ai-governance-installed-no-sessions-746x431@2x.png)

## Sessions, tokens, and models

With fleetd 1.64.0 or later, the dashboard reads coding agent sessions for Claude Code, Codex, Gemini CLI, Copilot CLI, and Cursor in every user's home folder. A session counts on the day it was last active, under the last model its main agent used, including its sub-agents' tokens. Cursor doesn't record models or token counts, so it shows up in sessions only.

![Sessions by model on Fleet's work computers, last 7 days](../website/assets/images/articles/12-days-of-dex-ai-governance-sessions-by-model-557x604@2x.png)

On our computers, 42% of last week's sessions ran on Claude Opus 5.5, followed by Claude Haiku 5.5 and Claude Sonnet 5.5. The output tokens chart shows the mix over time, model by model, and there Claude Opus 5.5 produces most of the output, ahead of Claude Fable 5.2 and Claude Opus 4.8.

![Output tokens per day by model across Fleet's computers](../website/assets/images/articles/12-days-of-dex-ai-governance-output-tokens-per-day-1314x534@2x.png)

Model and token counts matter for more than curiosity. Nick Fohs, senior manager of enterprise security at Reddit, made the cost case:

<div purpose="attribution-quote">

*People also want to see the efficacy of the agents. If you're just burning tokens on error processes, your business is wasting money.*

**Nick Fohs**

Senior Manager, Enterprise Security, Reddit
</div>

## Company account or personal one

The same session data shows how each agent is signed in: with a company account, a personal account, an API key, a cloud provider, or GitHub. A company account is an email at one of your identity provider's domains. That's the line between work that's covered by your company's agreements and work that isn't.

![How coding agents sign in on Fleet's work computers](../website/assets/images/articles/12-days-of-dex-ai-governance-how-agents-sign-in-746x431@2x.png)

On our computers, company sign-ins outnumbered personal ones 49 to 4. Those 4 are the conversation worth having.

## Totals, not people

Agent usage leaves each computer as counts per day, agent, model, and sign-in type, plus only the domain of a sign-in email. The dashboard shows totals, not individuals, and it never shows command lines, launch arguments, environment values, or usernames. You can govern how AI is used without reading anyone's prompts.

## Write the policy where you see the data

The AI policy section turns what you see into a decision. Pick a posture for the whole company: "Visibility first," "Sanctioned tools," or "Strict." Then mark each product and each model as sanctioned, unreviewed, or restricted.

Only people who can edit the dashboard can change these decisions, and every change is logged with who made it and when. John Marcante, US CIO at Deloitte and former global CIO of Vanguard, listed the questions every company should be able to answer:

<div purpose="attribution-quote">

*Can we see which agents are operating? Do we know what they're allowed to do? Who's accountable for the outcome?*

**John Marcante**

US CIO, Deloitte
</div>

Jason Walton, VP of information security at Schrödinger, added the reason to decide early: "It's so much easier to never give something to somebody than take it away later."

## Enforce it with Fleet

A decision on a dashboard only matters if something enforces it. The "Enforce it in Fleet" panel gives you the Fleet policies that match your choices. The baseline policy fails on any computer where an AI agent runs with permission checks off. Restricting a product or a model, or requiring company sign-ins, adds a policy for each.

![Enforce it in Fleet: policies ready to copy as YAML](../website/assets/images/articles/12-days-of-dex-ai-governance-enforce-it-in-fleet-746x624@2x.png)

Copy them as YAML, add them to your GitOps policies file, and automate a script or a ticket when one fails. The policy lives in code, gets reviewed in a pull request, and applies to every computer you manage.

The dashboard is where the policy gets set. When someone asks a narrower question, such as "Which computers have Codex installed?" or "Which computers are failing the AI policy?", ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), or check the policy in Fleet.

## Decide once, enforce everywhere

AI policy doesn't have to be a PDF nobody reads. When the data, the decision, and the enforcement sit together, the policy stays current because the people setting it can see what it's governing.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
- **Day 4, Dec 10:** [How many days does an update take to reach every computer?](/articles/how-long-patches-take-to-land)
- **Day 5, Dec 11:** [Every AI tool, MCP server, and risky setting on your computers](/articles/ai-tools-mcp-servers-and-risky-settings)
- **Day 6, Dec 14:** Which coding agents your teams use, which models they run, and what's allowed (this article)
- **Day 7, Dec 15:** [Find the computers that went quiet and the Macs stuck on bad Wi-Fi](/articles/quiet-computers-and-bad-wifi)
- **Day 8, Dec 16:** [How much energy your computers use, and why they won't sleep](/articles/computer-energy-use-and-sleep-settings)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up AI governance and the other eight dashboards, including the AI policy section. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow, but there the AI policy decisions and change log don't save.
- **Get a demo:** [Talk to us](/contact) about governing AI tools across macOS, Windows, and Linux.

*This is day 6 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Next: the computers that went quiet and the Macs stuck on bad Wi-Fi.*

<meta name="articleTitle" value="Which coding agents your teams use, which models they run, and what's allowed">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-14">
<meta name="category" value="articles">
<meta name="description" value="Day 6 of 12 days of DEXmas: see coding agent sessions and tokens by model and sign-in, then set and enforce an AI policy with Fleet.">
