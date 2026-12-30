# GitHub

Each agent is a **GitHub App of its own** in your organization. It reads, pushes, reviews and comments as itself, with the permissions and the repositories you choose. An issue, a review or a mention at [GitHub](https://github.com) wakes the agent it names.

**Nobody has tried this version with a real organization yet.** It is tested against what GitHub documents. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

You need the **organization**, as in `github.com/acme`. Leave both addresses as they are, unless you host GitHub yourself: then give your server's, such as `https://github.example.com`, and its API's, `https://github.example.com/api/v3`. On github.com the form's **Test** says whether GitHub shows such an organization. It hides some from strangers, and one of those can be connected all the same.

Then choose **which GitHub activity should reach your agents**:

- **Repositories where an agent's app is installed.** Nothing else to set up. Each agent hears about its own repositories.
- **Every repository in the organization, including new ones.** This takes a token of an organization owner: a classic one with the scope `admin:org_hook`, or a fine-grained one that may read and write the organization's webhooks. Crewlet keeps one webhook with it, and no agent ever has it.

Crewlet makes the webhooks at GitHub itself and keeps them right. An edit made there is undone on the next pass. After a time without Crewlet it has GitHub send again what it missed, up to three days back.

## Turn an agent on

1. Choose its permissions, and its repositories if it should not have all that its app is installed on.
2. Press **Create app on GitHub**. GitHub shows a page that is filled in already. Whoever may manage the organization's apps confirms it.
3. Press **Install app on GitHub** and pick the repositories. An organization owner does this, or allows it.

GitHub hands the app's key to Crewlet, once. There is nothing to copy.

| Permission | What it allows |
|---|---|
| Contents | Read the code. With write: push, make branches and merge |
| Issues | Read issues. With write: open, change and comment on them |
| Pull requests | Read pull requests. With write: open, review and comment on them |
| Checks | Read what checks say of a commit. With write: report one |
| Actions | Read workflow runs and their logs. With write: start, cancel and repeat one |
| Deployments | Read deployments. With write: make one |
| Workflows | Change the files in `.github/workflows` |

Every token is asked for with these permissions and repositories alone, whatever else the app may do, and is good for an hour.

| You do | At GitHub |
|---|---|
| Give a permission that the app has, or take one away | The agent's next token has it, or no longer has it |
| Give one that the app lacks | You add it to the app, then an owner accepts it. The agent's row says which, and links there. Meanwhile the agent works with what it had |
| Give it a repository that the app is not installed on | You add it to the installation. The row links there |
| Turn the agent off | The installation is suspended. The app and its key stay |
| Turn it on again | The installation is active again. One that a person suspended is theirs to take up |
| Remove its access | The app is uninstalled. Only a person can delete it, and the row links there |

## What an agent can do

**git and `gh` in its box are signed in as the app**, for as long as a run lasts. `git clone https://github.com/acme/shop` and `gh pr create` need no login. Commits in a repository at GitHub are the app's, and GitHub shows them so.

The token stands in no variable, since one lasts an hour and a run may last longer. For a tool that wants it in one, ask `gh` for it each time:

```sh
GITHUB_TOKEN=$(gh auth token) some-tool
```

**The tools of [GitHub's own tool server](https://github.com/github/github-mcp-server)** are there on github.com: repositories, issues, pull requests, users, and workflow runs with their logs. GitHub runs that server for github.com alone, so an agent at a server of yours has git and `gh`.

## What wakes an agent

- An issue or a pull request is assigned to it, or taken from it.
- Its review is asked for.
- Somebody mentions it, as `@acme-ada`.
- Its pull request is reviewed, merged or closed.
- Somebody writes in an issue or a pull request that it takes part in.
- A workflow run that it started has failed.

What happens to one issue or pull request is one conversation. An agent is not woken by what it did itself.

For a person to be mentioned by an agent, give their **GitHub username** on their own page.

## Your code in Crewlet

- A link to a pull request in a chat shows its title and whether it is open or merged.
- A task can wait until a pull request is merged.
- An agent can ask to merge one. Once that is allowed, Crewlet merges exactly the commit it asked about, as that agent's app.
- Checks that you require for such a merge under **Delegated decisions** go by the names GitHub shows. For a workflow that is the name of its job, not of the workflow.
- An agent can wait for something at GitHub: the latest run of a workflow, a text in its logs, the checks of a branch, or a deployment.

## The atlas

Once an hour, unless you set another interval, Crewlet reads:

| It reads | Permission | The atlas gets |
|---|---|---|
| Repositories | Metadata, which every app has | Each repository that an agent's app is installed on |
| Workflows | Actions | Each workflow and whether its latest run passed |
| Deployments | Deployments | Each environment, its latest deployment and the address it serves |

It is read as your agents, so it holds what they reach together. A repository that no app covers is not there.

## What it does not do

- **It has no account of its own.** With no agent on, nothing at GitHub is read.
- **It never holds** a permission over members, secrets, variables, environments, runners or the organization itself.
- **It can't delete an app.** GitHub leaves that to a person.
- **An app that is made while GitHub can't reach Crewlet has no webhook.** Its agent works, and hears nothing. Once GitHub can reach Crewlet, the agent's row says what to tick in the app's settings. GitHub leaves that to a person too.
- **It can't see that somebody unticked Active** under Webhook in an app's settings: GitHub's API doesn't say it. That agent then hears nothing until it is ticked again.
