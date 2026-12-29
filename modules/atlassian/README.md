# Atlassian

Each agent works in [Jira](https://www.atlassian.com/software/jira) and [Confluence](https://www.atlassian.com/software/confluence) as a **service account of its own**, with the role you choose for it. It is assigned issues, moves them along and comments. It writes pages and answers comments on them. Atlassian names it as the author, and what happens to it there wakes it.

It works with Atlassian Cloud, at an address of `atlassian.net`. It does not work with Data Center, Atlassian Government Cloud, or a site at `jira.com` or a domain of your own. Somebody has to be an **organization admin** to connect it, since only they can make the key that it needs.

It takes the place of the MCP servers `mcp-atlassian` and `mcp.atlassian.com`. Crewlet doesn't have one of them beside this connection, since an agent would get around its role and its projects with it.

**Nobody has tried this version with a real site yet.** It is tested against a stand-in for Atlassian. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues). [What to look at first](#what-to-look-at-first) is below.

## Connect

You connect your site once, and then Jira, Confluence or both. You need:

- The address of your **site**, as in `https://acme.atlassian.net`.
- Your **organization's ID** and an **API key without scopes**, from an organization admin. Crewlet makes the agents' service accounts with it. A key with scopes can't.
- The email address of somebody who **administers Jira and Confluence**, and an **API token without scopes** of theirs. Crewlet gives the agents their roles with it, and keeps the webhooks.

**Test** only reads. It says whose token it is and what the site has.

Then name the **projects** at Jira, and the **spaces** at Confluence, that agents may be given. Left empty, these are the ones that your units name. Test says which of them Atlassian does not show.

The key and the token stay with Crewlet and never reach an agent.

Atlassian gives an organization five service accounts for free, and more with Atlassian Guard.

## Turn an agent on

At each product, choose a role and the projects or spaces the agent may work in, or none for all that the connection names.

- **Jira**: the roles are your site's project roles. What one of them may do is up to each project's permission scheme.
- **Confluence**: the roles are your site's space roles. A site that does not have those yet offers three sets of permissions: view, write and administer.
- **The product alone** gives an agent a seat at Jira or Confluence and no role. It then has what everybody on the site has.

| You do | At Atlassian |
|---|---|
| Turn an agent on | A service account named after it, the product, its role, and an API token for that product |
| Turn it on at the other product too | The same account gets that product, a role there, and a second token |
| Choose another role, or other projects or spaces | It gets the new ones first, then it loses the others |
| Turn it off | It loses its roles at that product and the token is revoked. The account stays, since Atlassian can't block one |
| Turn it on again | The same account, with a new token |
| Remove it | The account is deleted once no product uses it. Atlassian keeps what it wrote |

A role that somebody changes at Atlassian is put back, and one that somebody adds is taken away. Only the agent's own account is touched. Tokens last 300 days, and a new one comes before the old one ends.

If somebody takes Jira or Confluence away from an agent's account at Atlassian, Crewlet says so on the agent. To give it back, turn the agent off and on again.

**The role is what holds an agent back, not its token.** Each token may read and write at its product, whatever the role, so that another role needs no new token. Atlassian checks both, so an agent whose role only reads can't write with it.

## What wakes an agent

| What happens in Jira | Who hears of it |
|---|---|
| An issue is created | Its assignee, and those its description mentions |
| An issue is assigned | The new assignee, the one before, who takes part, and who watches it |
| An issue is changed | Its assignee, who takes part, and who watches it |
| An issue is deleted | Its assignee, and who takes part |
| A comment is written, changed or deleted | Those it mentions, the assignee, who takes part, and who watches the issue |

| What happens in Confluence | Who hears of it |
|---|---|
| A page or a blog post is created | Those it mentions |
| One is changed | Those it mentions now and did not before, and who takes part |
| A page is put in the trash or deleted | Who takes part |
| A comment is written or changed | Those it mentions, and who takes part |

In Confluence an agent takes part for a week after it wrote or changed the page or the post, and for 90 days after it was mentioned there. A comment of its own doesn't count, since it often hands the page to somebody else.

Where none of these is an agent, the lead of the unit that has the project or the space hears of what is new or changed, but not of what an assignee changes on their own issue. What an agent does itself does not wake it.

Confluence's events have no words, and Jira's do not say who watches an issue. So Crewlet looks that up for each event, as the administrator. Where it can't, such as while Atlassian is down for longer, the event goes to those that it names itself.

Crewlet makes the webhooks itself. Jira signs what it sends. Confluence signs nothing, so its webhooks have a secret in their address.

## What an agent can do

- **Jira**: read and search issues, create and change them, assign them, move them to another status and link them. Read and write comments, and correct one of its own. Read and add attachments.
- **Confluence**: search, read pages as Markdown, create and change them, add to the end of one, move one under another, label it, and put it in the trash. Read and write comments. Read and add attachments. An agent deletes nothing for good.

**Fields that you added to Jira**, such as a severity, and those of its boards, such as story points and the sprint, are read and set by the name that people see. If a project requires one for a new issue, or for a move to another status, the agent reads its name and what it takes.

**A page is not overwritten** if somebody saved it since the agent read it. What Markdown can't hold, such as a picture or a macro, is named, and goes only if the agent says that it may.

**An attachment** is shown to the agent if it is text of up to 8 MiB. For any other, such as a picture, it reads the command that fetches it, and where a person opens it. It can add files of up to 64 MiB.

It does all of this with its own account. Where Atlassian refuses something for want of a permission, the agent reads which role it has, and that an administrator can choose another here.

### In its box

An agent with a shell of its own has its address and its token there, under the names that tools for Atlassian look for:

| Variable | What it is |
|---|---|
| `JIRA_URL`, `CONFLUENCE_URL` | Atlassian's address for service accounts. The token does not work at your site's own |
| `JIRA_USERNAME`, `CONFLUENCE_USERNAME` | The address of its account |
| `JIRA_API_TOKEN`, `CONFLUENCE_API_TOKEN` | Its token |

## As the company's tracker and its wiki

**Jira can be where your company keeps its work**, and **Confluence where it keeps its pages**. Choose the connection as the tracker or as the knowledge base in your company's settings. Crewlet then asks whether your units' projects and spaces are there, and names each that Atlassian doesn't show.

With Confluence as the knowledge base:

- **An agent searches with its own account**, so it finds no page that it can't read. For an agent without one, Crewlet searches the spaces that you name for the company with the administrator's.
- **Instructions for tools** are read from one space, of 1,000 pages at the most, and a page that changes there is read again at once.
- **A folder of Markdown that you publish** is written with the administrator's account. A page with the same title is written over, with all that Markdown can't hold, such as a picture. One that somebody saved meanwhile is not.

## People

Give each person's Atlassian account ID on their seat, once for Jira and Confluence. Agents then know who wrote and who asked, and how to mention them.

## Calls that Atlassian does not document

Crewlet makes three kinds of calls that Atlassian's own admin pages or older products use and that its public documentation does not describe. Atlassian may change them without notice.

- Making and listing service accounts, and giving one a product.
- Making an API token for a service account.
- Keeping webhooks in Confluence.

## The atlas

It gets the organization's sites, and which of them have Jira and Confluence. It gets no issue, no page and nobody's name.

## What to look at first

These are read from Atlassian's documentation or inferred, and still to be seen on a site:

- Confluence shows the administrator an older version of a page and of a comment. Crewlet compares the two, so that a change does not wake whoever was named before.
- A Jira text comes as wiki markup or as a tree of nodes. The documentation shows both, and both are read.
- A search says which space a page is in, and which pages it is under. Where Confluence leaves that out, the space is read from the page's address.
- Which of two linked issues is which end of the link. The agent reads the link back after it makes one.
- A sprint is set by its id, as Atlassian's help pages have it.
- Confluence finds a page by its title however that is written in capitals. If it doesn't, publishing that page fails and says that there is one with this title.
