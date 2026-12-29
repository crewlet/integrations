# Datadog

A monitor's alert wakes the agent the monitor is tagged with. Each agent reads [Datadog](https://www.datadoghq.com) as a **service account of its own**, with the Datadog role you choose for it.

**Nobody has tried this version with a real organization yet.** It is tested against a stand-in for Datadog. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

You need two keys of the same organization, and the region it is in:

- An **API key**, from *Organization Settings > API Keys*.
- An **application key**, from *Organization Settings > Application Keys*. Crewlet acts as the user who made it. That user needs **User Access Manage** and **Service Account Write**, and a role that may manage integrations. The Datadog Admin Role has all of it.

**Test** only reads. It names the key or the permission that is missing.

Crewlet makes the webhook at Datadog itself and keeps its address right. An edit made there is undone on the next pass.

## Let alerts reach your agents

1. Add `@webhook-crewlet` to the message of each monitor whose alerts an agent should see. Without it Datadog sends nothing.
2. Tag the monitor `crewlet:<agent>`, for example `crewlet:ada`. A monitor may have the tag more than once, and each agent named is woken.

An alert whose tags name no agent wakes the **fallback agent**, who is told that it may not be theirs. With none chosen, such an alert is dismissed.

An alert, its recovery and the next alert of the same monitor are one conversation.

Both names can be changed in the settings. After another **webhook name**, monitors that still say the old one keep working, and the integration's page names the old webhook until you delete it at Datadog. Two companies that share one organization need two webhook names.

## Turn an agent on

Choose one of your organization's roles for the agent. Crewlet then makes its service account and an application key.

| You do | At Datadog |
|---|---|
| Turn an agent on | A service account with that role, and a key |
| Choose another role | The account moves to it, and is never without a role |
| Turn it off | The account is disabled and its keys are deleted |
| Turn it on again | The same account is enabled, with a new key |
| Make a new key | The new key is stored first, then the old one is deleted |
| Remove it | The account stays, disabled, since Datadog never deletes a user |

A role changed at Datadog is put back. An account that somebody else disabled stays off until a person turns it on again.

What a role allows is set at Datadog. **Datadog Admin Role** manages users, keys and billing.

## What an agent can do

It uses the tools of Datadog's MCP server, with its own key. An admin has to turn on **MCP Access** in Datadog's organization settings, and the agent's role needs `mcp_read`, and `mcp_write` for tools that change something. Datadog has no such server in the region US1-FED.

An agent can also wait for a monitor, with the check **The state of one of the organization's monitors**.

## Pages at Datadog

Ask Crewlet can send a person to your organization's own Datadog, in the region you chose: its monitors and the form for a new one, its API and application keys, its users and roles, and its webhooks.

## The atlas

Once an hour, unless you set another interval, Crewlet reads what Datadog watches:

| It reads | Permission | The atlas gets |
|---|---|---|
| Monitors | `monitors_read` | Each monitor and its state, and what its `service:` and `host:` tags name |
| Service catalogue | `apm_service_catalog_read` | Each service and the repositories it links |
| Hosts | `hosts_read` | Each host and its environment |
| Synthetic tests | `synthetics_read` | The address and the host name each running test asks |

The user behind the application key needs the permission. Without one, that list alone is left out, and the integration's page names what to grant. A list of more than 20,000 is left out too.

It never keeps a monitor's query or message, a test's headers, body or variables, anybody's name or address, or any tag but `service:`, `host:` and a host's `env:`.

## What it does not do

- **It can't prove that a delivery is Datadog's own.** Datadog signs nothing, so the webhook carries a long token instead, which Crewlet makes and checks.
- **It changes no monitor.** Adding the webhook and the tag to a monitor is yours.
