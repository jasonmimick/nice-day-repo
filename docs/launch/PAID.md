# Paid promotion plan: Nice Day Repo

Status: draft, 2026-12-19. Owner: Jason. Nothing has been bought.

niceday is free. Paid promotion buys attention, not revenue, so every dollar has
to show up as installs, stars or a harness integration. **Every price below is
from memory and unverified: check the rate card before booking.** Web searches
for this plan returned links only, not prices.

## Recommendation

**Launch organically first. Pay only to amplify what already worked.**

1. Weeks 1-2: run the organic plan in [GTM.md](GTM.md) (Show HN, Reddit, X,
   awesome lists, plugin directory, MCP registries). Spend nothing.
2. End of week 2: look at which channel drove installs and stars (see
   Measurement). Pick the message and audience that worked.
3. Weeks 3-6: spend on that audience with that message. Start with the $500
   test; move up only if cost per install is acceptable (a guess: under $5 per
   install is good for a free dev tool).

Do not pay before `v0.2.0` is tagged and the paste-in prompt works in Claude
Code, Codex and Cursor. Paid traffic to a broken install is wasted twice.

## Options

| Option | What you get | Price (unverified) | Fit | Source |
|---|---|---|---|---|
| Newsletter: TLDR (Dev or AI edition) | One sponsored slot to a large dev audience | Several thousand USD per slot; check rate card | Good for reach; expensive | [rate card](https://advertise.tldr.tech/audiences/software-developers/) |
| Newsletter: Changelog News | Sponsored mention in the weekly email and podcast | Low thousands USD; check pricing page | Good: open-source audience | [pricing](https://changelog.com/sponsor/pricing) |
| Newsletter: Console.dev | Sponsor slot in a dev-tools newsletter | Unknown; ask | Very good: dev tools focus. Also submit free first | none found |
| Newsletter: Cooperpress (Golang Weekly, others) | Classified or main sponsor slot | Classifieds a few hundred USD; main slots more | Good, cheap; Go audience likes CLIs | none found |
| Newsletter: smaller AI-coding newsletters | Sponsor slot | $100-$1,000 | Best fit per dollar if the list is real; ask for open rates | [list of dev newsletters](https://github.com/jackbridger/developer-newsletters) |
| EthicalAds | Contextual, privacy-preserving ads on docs sites (Read the Docs and others), CPM | Minimum campaign likely around $1,000+; check | Good for developers; no tracking | [pricing](https://www.ethicalads.io/advertisers/pricing/), [FAQ](https://www.ethicalads.io/advertisers/faq/) |
| Carbon Ads (BuySellAds) | One small ad on dev sites | Monthly minimums, likely $1,000+; check | OK; less targeted to agents | [info](https://carbonads.net/more-info) |
| Reddit ads | Promoted post in r/ClaudeAI, r/ChatGPTCoding, r/programming interests | Low daily minimum (about $5/day); CPC varies | Good if the organic post did well there; reuse its copy | none found |
| X ads | Promoted post, keyword and follower targeting | No fixed minimum; CPC varies | Fair; boost the launch thread if it got organic traction | none found |
| YouTube dev creators | Sponsored segment or dedicated video on agent workflows | Small channels (10-50k subs) a few hundred to ~$2,000; larger more | Very good: a live demo of scan, tow, release sells the safety story | none found |

Skip: Google search ads (nobody searches for this yet), LinkedIn ads (expensive
per click; post organically instead), and anything that buys stars or upvotes.

## Three budgets

### $500: test one channel

- Reddit: about $250, a promoted copy of the best-performing organic post,
  targeted to r/ClaudeAI and r/ChatGPTCoding interests, 7-10 days.
- X: about $150 boosting the launch thread or a short screen recording of
  `scan`, `tow`, `release`.
- Reserve about $100 for one small AI-coding newsletter classified or a
  Cooperpress classified.

Goal: learn the cost per install. Expect roughly 50-150 installs if it works.

### $2,500: one good placement plus a test

- One mid-size newsletter slot: Changelog News, Console.dev or a Golang Weekly
  main slot (about $1,000-$1,500).
- One small YouTube creator who covers Claude Code or Codex workflows (about
  $500-$800) for a 60-90 second demo.
- Reddit or X, about $300-$500, on whichever won the $500 test.

Goal: a steady stream of installs for 2-3 weeks and one reusable video.

### $10,000: a short campaign

- One large newsletter slot (TLDR Dev or AI, about $3,000-$5,000; check).
- Two or three YouTube creator integrations (about $2,000-$3,000 total).
- EthicalAds campaign on developer docs sites (about $1,000-$1,500).
- Reddit and X retargeting of the best ads (about $1,000).
- Keep about $500 for a second slot in whichever newsletter performed best.

Goal: reach group 3 in GTM.md (teams running many agents) and land at least one
harness integration conversation. Only spend this after the $2,500 round
returns a cost per install you are happy with.

## Measurement

1. **UTM links.** Every paid placement links to the README or Pages site with
   its own tag, for example
   `https://jasonmimick.github.io/nice-day-repo/?utm_source=tldr&utm_medium=newsletter&utm_campaign=launch-v020`.
   GitHub does not show UTM parameters to repo owners, so send paid traffic to
   the Pages site if it has analytics, or use a distinct short link per
   placement whose clicks you can count. Repo Insights > Traffic shows
   referring sites for 14 days; screenshot it weekly.
2. **Release download counts.** The `gh api` one-liner in GTM.md sums
   downloads of the `niceday-*` assets. Record it before and after each
   placement; the difference is the best install signal we have. Homebrew
   installs count too (the formula downloads the same assets). It misses
   `go install` users, and CI inflates it.
3. **Stars and issues.** Stars per day from the repo page; issues opened by
   people outside the project.
4. **Cost per install** = spend / (downloads after - downloads before),
   compared against the organic baseline from the same days of the week before.

Keep one table per placement (date, spend, clicks, download delta, star delta,
notes) in the same GitHub discussion as the GTM metrics.
