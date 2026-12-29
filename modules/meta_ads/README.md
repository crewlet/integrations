# Meta Ads

Agents work on your Facebook and Instagram ads through [Meta's Marketing API](https://developers.facebook.com/docs/marketing-apis/): campaigns, ad sets, ads and creatives, audiences, insights, and the Pages, datasets, catalogs and lead forms that ads use.

**Agents work as your company's one system user, or each as one of its own**, and Crewlet holds each to its own ad accounts and its level. **An administrator allows what can cost more or what customers see**, and nothing goes past the limits that you set for each ad account. No agent ever holds a token.

> Nobody has tried this module with a real account yet. It is built and tested on what Meta publishes of its API, v27.0.

## Connect

1. In [Meta for Developers](https://developers.facebook.com/apps/), create a **Business** app in your business portfolio, or open yours, and add the **Marketing API**. Under **App settings > Advanced**, turn on **Require App Secret**. A token that leaks is then of no use by itself, and the check tells you while it is off.
2. In [Business Settings](https://business.facebook.com/settings/system-users), under **System users**, add an **Employee** system user, never an Admin one. Assign it the ad accounts that agents work on, with **Manage campaigns**, or with **View performance** where they only read. Assign it the Pages, datasets, catalogs and apps that your ads use.
3. Generate its tokens, for your app, and let each **never expire**:

   | Token | Permissions |
   |---|---|
   | Read | `ads_read`, and only others that read: `pages_show_list`, `pages_read_engagement`, `pages_read_user_content`, `instagram_basic`, `leads_retrieval`, `read_insights`, `read_audience_network_insights` |
   | Operate, where agents change something | `ads_management`, `pages_read_engagement` and `pages_show_list`, and what your agents' work takes, such as `pages_manage_ads` and `catalog_management`. Never `business_management` |
   | Admin, for changes of the business | `business_management` too |

4. Give the app's ID, its secret and the tokens.
5. Under **Spending**, set for each ad account how much one change may add to a day and how much a day may come to. Without both, nothing that costs more is made there.

Each call is made with the token that may do the least of those that cover it. A read is never made with the admin token. A token that may do more than it is for, is of another app or is of another user is refused.

**A token that you paste is not renewed.** Crewlet says when it ends, and you paste a new one.

## Turn an agent on

Choose the agent's **ad accounts** and its level:

| Level | The agent may |
|---|---|
| Read | Read all that its ad accounts hold, and their insights |
| Operate | Also change at once what can't cost more and nobody sees, and ask for the rest |
| Administer | Also ask for changes of an ad account, production events, and archives and deletes, which nobody can undo |

The business portfolio, Pages, datasets, catalogs, apps and billing are in no ad account. An agent reaches those by themselves only where you turn on **What no ad account owns**, and then all that the system user is assigned.

Under **Account** you choose whom Meta sees:

| Account | What it means |
|---|---|
| The company's | There is nothing to set up. Meta writes every change down as the one system user's, and which agent made it stands in Crewlet's own records |
| Its own | Crewlet makes the agent an Employee system user, `crewlet-` and its handle, and Meta writes down each of its changes as that one's |

### System users of their own

Crewlet makes them with the token of an **Admin** system user, which it uses for nothing else:

1. In Business Settings, under **System users**, add an **Admin** system user, or open yours, and generate a token for your app with `business_management` and `ads_management`.
2. Paste it in the connection's settings as **Admin system user's token**, with the **Business portfolio ID** from **Business Settings > Business info**.

Such an agent has its ad accounts and nothing else, at the tasks of its level:

| Level | Tasks | Its token has |
|---|---|---|
| Read | View performance | `ads_read`, and what your tokens have of the permissions that only read |
| Operate | Manage campaigns, View performance | `ads_management` and `ads_read`, and what else your tokens have but `business_management` |
| Administer | Manage ad account and the two above | All of that, and `business_management` |

- **Its token lives for 60 days**, and Crewlet makes another before it ends. The one before is revoked first, so for a moment the agent's calls are refused.
- **A permission that your tokens get later** comes to the agent with its next token. Make that at once with **New token** on the Agents tab.
- **Pages, datasets and catalogs** you assign to its system user yourself, in Business Settings.
- **Turned off, or back to the company's**, it loses its ad accounts and its token. Meta deletes no system user, so it stays there, and is used again when the agent is turned on.
- **Meta lets a portfolio have few system users.** Where it makes no more, the agent's row says so, and the agent can work with the company's.

## What an agent can do

| Tool | What it does |
|---|---|
| `operations` | Finds an operation of the API: which tool makes it, who allows it and what it takes at Meta |
| `read` | Makes any read on the agent's ad accounts |
| `accounts`, `list` | The ad accounts, and the campaigns, ad sets and ads in one |
| `insights` | What an ad account, campaigns, ad sets or ads brought and cost |
| `pause` | Pauses up to 50 things at once, without asking anybody |
| `enable` | Asks to set up to 50 things to run |
| `set_budget`, `set_bid` | Sets a budget, a bid or a bid strategy. A lower one at once |
| `change_targeting` | Asks to change the countries, ages and places of an ad set |
| `create_ad` | Makes an ad from a creative, or from an image and new text |
| `create_app_campaign` | Makes a campaign for app installs with its ad set and ads, all paused |
| `change` | Makes any other change |
| `administer` | Asks for account changes, production events, archives and deletes |

**What a change is depends on what it is made to.** A pause, a lower budget or bid, a new name and whatever is made paused are made at once. So are a creative on a paused ad, an audience that no active ad uses and a rule that only pauses. An earlier end is made at once only where the budget is a daily one, since a budget for the whole run then goes out in fewer days. An administrator is asked for whatever starts or raises something, for what customers see, and for every field that nobody knows to be safe.

The administrator reads each value as it is now and as it will be, every text that customers will read, and what a day comes to before and after.

**What a day comes to** is the daily budgets of all campaigns that are active and have not ended, or of their active ad sets where those hold the budget. A budget for a whole run counts as what is left of it over the time that it still has: from its start, where that is to come, to its end, on the days of the week that its ad sets show ads. Whole days count, so 47 hours are one day, and the figure doesn't move while an administrator reads it. A campaign and its ad sets each have a start and an end, and the shorter time counts. Enabling an ad, a higher bid and other targeting add nothing to it, and an administrator is asked all the same. Meta may spend more than a daily budget on a given day.

**A call stays in one ad account.** All that it names is looked at first, and it is refused where any of that is in another. A Page, an app or a dataset has to be one that the ad account can use. What Meta answers is cut to the agent's ad accounts too.

**Several requests can be one change.** A campaign, its ad set and its ads are allowed once and made one after the other. Where Meta doesn't take one, those before it stay there, paused, and the agent reads which.

## Limits

- **No budget inside of something else.** An ad with a new ad set in it, budgets of several ad sets in one campaign update and a budget schedule in an ad set are refused, since nobody could tell what they add to a day. Each has a call of its own.
- **An automated rule** that raises something works at Meta by itself once an administrator allowed it. What it does later is not held to your limits.
- **Insights** for ads, with a breakdown or for more than 31 days are counted by Meta as a report. Where that takes long, the agent gets its number and asks again. The figures of the last 28 days may still change.
- **Meta allows a number of calls in an hour.** Agents' reads stop when a tenth is left, which is kept for changes. Each of your servers knows what Meta last told it. A new app has Limited access, about 300 changes an hour for each ad account and 40 more for each active ad. Meta gives Full access on the app's page after 500 calls in 15 days with fewer than 15% errors.
- **Four changes of a budget in an hour** for each ad set. Meta refuses a fifth, and the agent reads why.
- Amounts are in the ad account's currency. Meta counts eleven of them in whole units: CLP, COP, CRC, HUF, IDR, ISK, JPY, KRW, PYG, TWD and VND.
- Not offered: what Meta grants companies one by one (marketing messages, Managed Partner Ads, reach and frequency buying, child businesses), organic publishing, and batches that one can't hold to an ad account.
- **Meta's own Ads MCP server** (`mcp.facebook.com/ads`) reaches the same ad accounts, and what an agent does there passes your limits by. So Crewlet refuses to have it in the company beside this connection.
