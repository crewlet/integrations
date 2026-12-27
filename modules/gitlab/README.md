# GitLab

Each agent works at [GitLab](https://about.gitlab.com) as a **service account of its own**, with the role you choose for it. It is assigned issues, reviews merge requests and opens its own, and GitLab names it as the author. What happens to it there wakes it.

It works with GitLab.com and with a GitLab of your own, from version 19.1.

## Connect

You need:

- The path of your **top-level group**, as in `gitlab.com/acme`. The agents' accounts belong to it.
- A **legacy personal access token** with the scope `api`, from an owner of that group. On GitLab.com the owner has to verify their identity before GitLab makes service accounts for them.

**Test** only reads. It says whose token it is, what that person may not do, and which of the projects you named GitLab does not show.

The token stays with Crewlet and never reaches an agent. It ends on the day you chose at GitLab, and the integration's page says so before then.

### On a GitLab of your own

Give its address. With an **administrator's** token Crewlet can also block the account of an agent that you turn off, and the accounts can belong to the whole instance instead of the group.

## Turn an agent on

Choose a role, and the projects the agent may work in, or none for the whole group. The roles are GitLab's own and those that your group or instance made. **Developer** can push branches and open merge requests. Maintainer and Owner manage the project.

| You do | At GitLab |
|---|---|
| Turn an agent on | A service account `crewlet-<agent>`, its membership, and an access token |
| Choose another role | The membership changes. Where the role needs other rights, a new token replaces the old one |
| Choose other projects | It joins the new ones first, then it leaves the others |
| Turn it off | The account is blocked with an administrator's token. Otherwise it leaves the group and its projects. Its tokens are revoked |
| Turn it on again | The same account, with a new token |
| Remove it | The account is deleted. GitLab keeps what it wrote under the name Ghost User |

A token below Developer only reads: it can't comment. A membership that somebody changes at GitLab is put back. A new token comes before the old one ends.

An account that somebody else has under an agent's name is never taken. Choose another start for the usernames in the settings then.

## What wakes an agent

| What happens | Who hears of it |
|---|---|
| An issue is opened, or changed | Those it is newly assigned to, and those its description newly mentions |
| A merge request is opened, or changed | New reviewers and assignees, and those its description newly mentions |
| A comment is written, or changed | Those it mentions, the assignees, the author, and who takes part |
| An issue is closed or opened again. A merge request is approved, merged, closed or opened again | The assignees, the author, and who takes part |
| A pipeline fails | The agent that started it |

What an agent does itself does not wake it, but for its own failed pipeline. Confidential issues are not sent.

Crewlet makes the webhook itself, with a key of its own that GitLab signs with. It stands on the group where your plan has webhooks of groups (Premium), and otherwise on each project, 100 at the most. A new project gets its own with the next sync. If GitLab stops sending after failures, Crewlet wakes the webhook again.

## What an agent can do

It reads and writes issues, merge requests, comments and approvals, and reads pipelines and their logs, all with its own account. In its box `GITLAB_TOKEN` and `GITLAB_HOST` are set, as GitLab's own `glab` reads them.

## People

Give each person's GitLab username on their seat. Agents then know who wrote and who asked, and how to mention them.

## The atlas

It gets the group, its projects, each project's pipeline with its last result on the default branch, and the 20 environments nearest to production with the address each one serves. It never keeps a file, a variable, a description or anybody's name.

## What it does not do

- **It does not merge.** An agent brings a merge request to the point where it can be merged.
- **It does not read files through GitLab.** An agent reads code in its own checkout.
