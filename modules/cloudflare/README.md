# Cloudflare

Each agent has an **account API token of its own** at [Cloudflare](https://www.cloudflare.com), at the level you choose. Crewlet makes it, renews it and deletes it, with one token that a person makes once. In its box the agent has Cloudflare's own MCP server, signed in with its token.

**Nobody has tried this version with a real account yet.** It is tested against a stand-in for Cloudflare. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

You need the **account ID** from your account's [overview page](https://dash.cloudflare.com) and one **provisioner token**: an account API token that can make tokens. The connect form names each permission it takes. Leave out those of a level you never give, and that level is shown closed, with what to add.

The token has to hold every permission an agent is given, because Crewlet gives nothing the token does not hold. Name your **zones** to keep the agents to them. Otherwise they reach every zone of the account.

**Test** says how many zones it reaches, when it ends, which level it can't give and what else it could show.

## What each level allows

| Level | At Cloudflare |
|---|---|
| Read | Reads zones and their settings, DNS records, cache, transform, firewall and WAF rules, IP lists, certificates and analytics |
| Operate | All that Read does. Purges the cache and edits cache rules |
| Configure | All that Operate does. Edits transform and compression rules and every zone setting, the SSL mode and the security level among them |
| Secure | All that Configure does. Edits WAF rules and the account's IP lists |

What an agent lets through with **Secure** stays after its token has ended, so look at its rules when you take that level away.

No level changes a DNS record, a certificate or an origin rule. For one of those, give the agent the single permission beside its level, such as **DNS: Edit**, on the zones that need it and for as long as it takes. An agent can also ask you for it.

Some permissions are given to no agent: those that make tokens, manage the account's members, reach its billing or decide who signs in through Access.

## An agent's token

- It is named `crewlet-<agent>`. A token of that name that Crewlet did not make is never touched.
- It ends after 90 days, and gets a new value two weeks before.
- Changed at Cloudflare, it is put back to what you chose. Disabled there, it stays off until you decide.
- Turn the agent off and its token is disabled, then deleted. Turned on again, it gets a new one.
- One that ended while Crewlet was stopped for long is replaced. The old one stays in Cloudflare's list, where it can do nothing, until you delete it.
- An account has 500 of these tokens at most.

## In the atlas

Your zones, the names in them that point somewhere, whether Cloudflare stands in front of each, and their certificates with their end. With one more read permission for each, the provisioner token also shows Workers, Pages projects, Tunnels and R2 buckets. Everything else works without those.

Only A, AAAA and CNAME records are asked for, so a key in a TXT record is never read. Of a Pages project only its name is used. Cloudflare sends the project's variables in the same answer, and the module drops them unread.

An agent can wait for two things: **a zone's status**, and **whether a DNS record is there** and what it points at. Of a TXT record the second says only whether it is there.

## When something is refused

| What you see | What to do |
|---|---|
| Cloudflare did not accept the company's token | It is disabled, ended or another account's. Create a new one and replace it here |
| The company's token does not hold a permission | Add it to the token at Cloudflare. Its value stays the same |
| Cloudflare offers this account no permission of a name | The account lacks the product it belongs to. Choose another level |
| A zone is not found | Correct its name, or give the token access to it |
| The agent gets `403 "request is not authorized"` | It lacks one permission. Give it that one beside its level |
| The agent's MCP server refuses every call | Look whether somebody put an IP address filter on its token. The server refuses a token with one |
