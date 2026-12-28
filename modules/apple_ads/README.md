# Apple Ads

Agents work on your [Apple Ads](https://ads.apple.com) campaigns, for apps on the App Store and for brands on Apple Maps: campaigns, ad groups, keywords and negative keywords, ads and creatives, budget orders, reports, recommendations and the history of changes.

Apple has no account for an agent. So **every agent works as your company's one API user**, and Crewlet holds each to its own ad accounts and its level. **An administrator allows what can cost more or what customers see**, and nothing goes past the limits that you set for each ad account.

> Nobody has tried this module with a real account yet. It is built and tested on what Apple publishes of its API.

## Connect

1. In Apple Ads, an account administrator opens **Account Settings > User Management** and invites an **API user**, with a role on each ad account that agents work on (see below).
2. Crewlet makes a key for your company and shows its **public key** in the form. Sign in to Apple Ads as the API user, open **Account Settings > API** and paste all of it.
3. Apple then shows a **client ID**, a **team ID** and a **key ID**. Give all three.
4. Give the **organization ID** too if you want to be sure that the user is one of that organization.
5. Under **Spending**, set for each ad account how much one change may add to a day and how much a day may come to. Without both, nothing that costs more is made there.

The private key never leaves Crewlet, and nobody has to make or copy one.

| Role at Apple | What agents can do with it |
|---|---|
| API Account Manager, Admin | Everything |
| Limited Access: API Read & Write | Everything but budget orders and changes of ad accounts, for the campaigns that Apple lets the user see |
| API Account Read Only, Limited Access: API Read Only | Read |

An operation that the role does not allow is refused with the roles that do.

## Turn an agent on

There is nothing to set up at Apple. Choose the agent's **ad accounts** and its level:

| Level | The agent may |
|---|---|
| Read | Read all that its ad accounts hold, and their reports |
| Operate | Also change at once what can't cost more and nobody sees, and ask for the rest |
| Administer | Also ask for changes of an ad account, budget orders, and deletes that nobody can undo |

Apple Ads writes every change down as the API user's. Which agent made it stands in Crewlet's own records.

## What an agent can do

| Tool | What it does |
|---|---|
| `operations` | Finds an operation of Apple's API: which tool makes it, who allows it and which role it takes |
| `read` | Makes any read in one of the agent's ad accounts |
| `report` | What campaigns, ad groups, keywords, search terms or ads brought and cost |
| `pause` | Pauses up to 50 things at once, without asking anybody |
| `set_budget` | Sets a campaign's daily budget. A lower one at once |
| `set_bids` | Sets up to 50 bids. At once where all are lower |
| `upload_image` | Adds an image to a brand on Apple Maps |
| `change` | Makes any other change |
| `administer` | Asks for changes of an ad account, budget orders and deletes |

**What a change is depends on what it is made to.** A pause, a lower budget, bid or target CPA, a new name and a negative keyword are made at once. So is a change of a creative or a location group that nothing uses. A creative in an ad is what customers see. An administrator is asked for that, for whatever starts or raises something, and for every field that nobody knows to be safe. A call that changes several things is made at once where each of them would be.

The administrator reads each value as it is now and as it will be, and what a day comes to before and after.

**What a day comes to** is the daily budgets of all campaigns that are enabled and have not ended, also of those that show no ads right now. A higher bid adds nothing to it, since the daily budget still holds, and an administrator is asked all the same. On some days Apple spends more than a daily budget, and in a month no more than 30.4 times as much.

**A call stays in one ad account.** All that it names is looked at first, and it is refused where any of that is in another. What Apple answers is cut to the agent's ad accounts too. For an image, a product page and the name of a place Apple does not say in which ad account they are. There, only Apple's own check holds.

## Limits

- **One API user for each connection.** For a second organization, make a second connection.
- **Budget orders are not held to your limits.** An order is money for weeks and no part of a day, so an administrator reads each.
- **Apple allows a number of calls in a time.** Agents' reads stop when a tenth is left, which is kept for changes. Each of your servers counts for itself, so with several the reads can go a little further.
- The figures of the last three days may still rise, since Apple learns of an install late. Apple leaves out search terms that few people saw.
- Your server's clock has to be right: a key signs for ten minutes at a time.
- The Campaign Management API v5, which Apple turns off on January 26, 2027, is not used.
