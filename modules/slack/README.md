# Slack

Each agent is a **Slack app of its own** in your workspace. It hears what is said where it was invited, answers under its own name, and shows that it is at work on an answer. People write to it as they write to each other: in channels, in threads and alone.

**Nobody has tried this version with a real workspace yet.** It is tested against what [Slack](https://slack.com) documents. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues). [What to look at first](#what-to-look-at-first) is below.

## Connect

Slack has to reach Crewlet over HTTPS, for its events and for the way back from an approval.

You need an **app configuration token** of the workspace. Whoever may make apps there can generate one:

1. Open [your apps](https://api.slack.com/apps) at Slack.
2. Under **Your App Configuration Tokens**, press **Generate Token** and choose the workspace.
3. Copy the **refresh token**, which begins with `xoxe-`, and paste it into Crewlet.

Such a token works once and brings the next one, so use it nowhere else. Crewlet renews it by itself. It makes, changes and deletes apps, reads nothing in the workspace, and no agent ever has it.

## Turn an agent on

1. Crewlet makes the agent's app. Slack allows about one a minute, so a whole company takes a while.
2. Press **Approve in Slack** on the agent's row, and **Allow** on Slack's page. Slack lets only a person do this. A workspace can be set to have an admin approve apps first.
3. Invite the agent to its channels, with `/invite @ada`. It hears and reads nothing in a channel that it isn't in.

There is nothing to copy. For an agent to mention a person, give their **Slack member ID** on their own page.

| You do | At Slack |
|---|---|
| Turn the agent off | Its token is revoked, and Slack takes it out of its channels. The app stays |
| Turn it on again | You approve the app again and invite it again |
| Remove its access | The app is deleted. What it wrote stays |
| Change the app's permissions, events or addresses there | Crewlet puts them back at the next sync. The app's name, description, colour and icon are yours |

A new version of this module may ask for one more permission. The agent then works on with what it has, and its row asks you to approve the app again.

## What wakes an agent

- Somebody writes to it alone, or in a group of direct messages that it is in.
- Somebody mentions it, in any channel.
- Somebody writes in a channel that it is in, at the top level. It is told to answer only where it is asked or has something of its own to add.
- Somebody writes in a thread that it was named in or has written in, for 90 days after the last time.
- Somebody writes to everybody in a channel it is in, with `@channel`, `@here` or `@everyone`.

An edit, a deletion, a reaction and what Slack says of a channel, such as who joined it, wake nobody. Neither does what the agent wrote itself. In a thread it is shown what was said there before.

## What an agent can do

| Tool | What it does |
|---|---|
| `send_message` | Write in a channel, in a thread or to a person alone, in Markdown |
| `add_reaction`, `remove_reaction` | Put an emoji on a message, or take its own back |
| `read_channel`, `read_thread` | Read what was said, up to 200 messages at once |
| `read_file` | Read a shared file that is text, such as a log or a table, of up to 4 MB |
| `find_channels` | Find channels by name or topic, or list its own |
| `find_people` | Find people, apps and user groups, and how to mention each |

## Your workspace in Crewlet

Once an agent's app has been approved, a link to a message in your workspace is drawn as one, with Slack's logo. Until then it shows its address.

## The atlas

The workspace's ID, name and address, read as one of the agents' apps. Nobody in the workspace is listed.

## What it does not do

- **It takes over no app that is there already**, such as one that you made by hand. Delete that one at Slack.
- **It does not give an agent another token on request.** Turn the agent off and on for that.
- **It does not change user groups.** An agent finds and mentions them.
- **It does not search messages.** Slack has no search for an app's own token.
- **It reads no pictures and no PDFs.**
- **Only the first of several shared files is named** in what wakes an agent. Its tools name them all.
- **It can't tell that Slack stopped sending an app's events.** Slack does so once they have failed for an hour, and tells nobody. After an hour or more without Crewlet, the agents that have heard nothing since are named, with what to look at.
- **An app can be left over at Slack.** If the connection breaks off just as Slack makes one, nobody hears its ID, and Crewlet makes another. Delete the one without an agent under [your apps](https://api.slack.com/apps).
- **A permission that somebody added to an app at Slack and approved there** is taken out of the app, and stays on its token until the agent is turned off and on.

## What to look at first

Slack's pages leave these open:

- Whether Slack checks the address of the events by itself as it makes an app. If an agent hears nothing, open its app, go to **Event Subscriptions** and press **Retry** beside the address.
- Whether a mention that an agent writes, such as `<@U024BE7LH>`, reaches the person.
- Whether an agent is woken by an edit that names it for the first time.
- Whether approving an app again gives its token a permission that is new.
- Slack means to replace the call that shows an agent at work (`assistant.threads.setStatus`) with another one (`agents.sessions.setStatus`).
