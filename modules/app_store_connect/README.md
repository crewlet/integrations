# App Store Connect

Each agent works on the apps you give it at [App Store Connect](https://appstoreconnect.apple.com), with a **team key of its own**: listings, reviews and replies to them, TestFlight, custom product pages, in-app events, purchases and subscriptions, prices, and the team's devices, certificates and profiles. Apple records what an agent submits under its key, and you can revoke that key alone.

A team key reaches every app of its team. So Crewlet holds each call to the agent's own apps, and **an administrator allows what customers will see** before it is sent.

**Nobody has tried this version with a real team yet.** It is tested against what Apple documents. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

1. The Account Holder requests access to the API once, under [Users and Access > Integrations](https://appstoreconnect.apple.com/access/integrations/api).
2. Give the **issuer ID**, which stands above the team keys on that page.
3. Give the **vendor number** too if an agent is to read sales. It stands on **Payments and Financial Reports**.

The company has no key here. You make one for each agent when you turn it on, and the first agent's key shows whether the issuer ID is right.

## Turn an agent on

Apple lets only the Account Holder or an Admin make a key, on its website:

1. Under **Team Keys**, press **Generate API Key**. Name it `crewlet-` and the agent's handle, and give it the role below. Never Admin.
2. Press **Download API Key** on its row. Apple offers the file once.
3. Choose the file for the agent or paste all of it, give the key ID, and press **Test**.

Until one agent is on, the list of your apps is empty: name the first app by its Apple ID, the digits in its address.

| Level | The key's role | The agent may |
|---|---|---|
| Read | Marketing, or **Sales** to read sales | Read all that its apps hold |
| Operate | App Manager, or **Customer Support** to answer reviews | Also change what nobody outside the team sees, and ask for what customers or external testers see |
| Administer | App Manager | Also ask for changes to the team's account, and for deletes that nobody can undo |

**Test** reads only. Apple has no call that names a key's role, so it is told from six reads whose roles Apple publishes. A key that is an Admin's, of another team, or with a role that does not fit the level is refused, with what to do.

**What no app owns** (beta testers, devices, certificates, reports of the whole team) an agent works on only where you turn that on for it.

Later:

- **Another role or a new key.** Apple can't change a key's role. Make a new key, hand it in, and **revoke the old one** at Apple.
- **Turned off.** The key is deleted here at once. It stays good at Apple until you revoke it there.

Nobody checks at Apple that an old key was revoked. Look under **Team Keys**.

A key signs for a few minutes at a time, so your server's clock has to be right. Where Apple refuses a key and the clocks differ, the agent's row says that.

## What an agent can do

| Tool | What it does |
|---|---|
| `operations` | Finds an operation of Apple's API: what it does, who allows it and which role it takes |
| `read` | Makes any read on the agent's apps. A sales report shows its apps' rows alone |
| `change` | Changes something of its apps. A draft's text or an internal test at once, all that others see after an administrator allows it |
| `administer` | Asks for changes to the team's account, and for deletes that nobody can undo |
| `reviews` | Reads an app's reviews, never the reviewer's name |
| `reply_to_reviews` | Asks to post 1 to 10 replies, each shown beside its review |
| `sales` | Reads a day's units and proceeds, each currency by itself |

**What a change is depends on what it is made to.** The text of a version in Prepare for Submission is a draft's. The same text of the live version is what customers see. Where Apple does not say which it is, an administrator is asked.

The administrator reads each value as it is now and as it will be. A few things, such as age ratings and subscription prices, Apple shows to nobody by themselves, and the question says so.

A call that names anything of another app is refused before it is sent, wherever in the call that stands.

What only the Account Holder or an Admin may do stays with them: no agent has such a key.

## Limits

- **Apple allows each key a number of calls an hour.** An agent's reads stop when a tenth is left, which is kept for changes. Each of your servers counts for itself, so with several the reads can go a little further.
- A reply has at most 5,970 characters, and Apple publishes it within a day.
- A sales report comes about 8 a.m. Pacific time on the day after.
