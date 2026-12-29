# Expo

Each agent has a **robot user of its own** at [Expo](https://expo.dev), with the role you choose and its own access token. With the EAS CLI in its box it reads builds, submissions and updates as itself and, where its role allows, starts builds and publishes updates. Expo names the robot behind each one.

Expo makes robots only on its website, so a person makes each one and pastes its token. The module checks who the token is before it is used, and on every pass after that. It changes nothing at Expo.

**Nobody has tried this version with a real account yet.** It is tested against a stand-in for Expo. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

You need the **account name**, as in `expo.dev/accounts/<name>`: the account or organization your projects belong to.

## Turn an agent on

1. On the account's **Settings > Access tokens** page, press **Add robot**. Name it `crewlet-` and the agent's handle, and give it the role you chose for the agent.
2. Press **Create token** on the robot's row. Expo shows the token once.
3. Paste it for the agent and press **Test**.

| Level | Role at Expo | What Expo says it allows |
|---|---|---|
| Viewer | Viewer | View all projects |
| Runner | Runner | View all projects and perform low-risk actions on them |
| Developer | Developer | Create builds, publish updates to unprotected channels and manage credentials |
| Release Manager | Release Manager | Everything a Developer does, and publish to protected channels |

A token is refused where it is a person's, where its robot has no role on this account or belongs to another agent, and where the role is Admin, Owner or one of your own making.

**Before you give an agent Developer,** protect the channels it must not publish to and the signing credentials it must not use, both under Expo's [protected resources](https://docs.expo.dev/eas/protected-resources/).

**Builds and updates that an agent starts count against your account's plan.** Runner and every role above it can start them.

Later:

- **Another role.** Crewlet can't change a robot's role. Choose it for the agent, and give the robot the same one with **Edit robot** at Expo.
- **A new token.** Create one on the same robot's row and paste it. Then delete the old one there: until you do, it still works.
- **Turned off.** The agent's token is deleted here at once. Its robot stays at Expo until you delete it there.

## What an agent can do

Its box has the token as `EXPO_TOKEN`, which the EAS CLI reads in place of a login:

```sh
npx eas-cli@27.2.0 build:list
npx eas-cli@27.2.0 build:view <build-id>
npx eas-cli@27.2.0 submit --platform ios --latest
```

A command acts on the project in the working directory. A person links that project once with `eas init`, which writes `extra.eas.projectId` into its app config.

| The CLI says | Do this |
|---|---|
| `EAS project not configured` | Run `eas init` in the project and commit what it writes |
| A permission error on a build, an update or a submission | Choose a higher level for the agent, and give its robot the same role at Expo |
| A permission error on a protected channel | Publish it yourself, or make one agent Release Manager |

## Your projects in the atlas

Optional. Make one more robot with the role **Viewer** and paste its token under **Token of a robot for the atlas**. The atlas then shows each project with its repository, and for Android and iOS whether the latest build passed. Agents can also be told when a build is done, with the check **The latest build of a project on one platform**.

It reads a project's name and repository, and a build's platform, status, versions and time. It never asks for a credential, an environment variable, a log or an artifact.

A person's token and any role but Viewer are refused, and one robot can't be the atlas's and an agent's at once.

## Pages at Expo

Ask Crewlet can send a person to your account at Expo: its projects, its access tokens, and each project's builds and channels.

The pages of a single project need the atlas's robot, which is where the projects come from. A project whose name in the address has an `_` or a `.`, or more than 40 characters, isn't offered on its own.

## What it does not do

- **No events.** A finished build wakes nobody by itself. An agent waits for one with the check above.
- **Expo's MCP server** isn't part of it: it signs in as a person, not as a robot. Add it under **Tools > MCP servers** if you want it for the whole company.
