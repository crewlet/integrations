# Google Cloud

Each agent has a **service account of its own**, at the level you choose, on the projects you choose, and signs in to it for an hour at a time. Cloud Audit Logs name the agent behind every call. With `gcloud` in its box, and through Google's own MCP servers, it reads your infrastructure and, where its level allows, changes it.

**No key of an account is made or downloaded.** A project of Crewlet's own holds the accounts, and trusts what this connection signs with a key that never leaves Crewlet (Workload Identity Federation).

**Nobody has tried this version with a real account yet.** It is tested against what Google documents. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

Your agents can work in Google's [other products](#googles-other-products) too: AdMob, AdSense, Google Ads, Google Analytics, Google Play or Search Console. They rest on the same setup.

## Connect

You need to be able to make a project, and to be an Owner of the projects that agents will work in.

1. Type an **Identity project ID** for a new project, such as `crewlet-acme-4821`. The script makes it. It has to be Crewlet's alone, since whoever administers its accounts could act as each of them.
2. Under **Projects to prepare**, name the projects that agents may work in. Under **Roles agents may ask for**, name single roles that you may want to give beside a level.
3. To [see what the projects run in the atlas](#your-projects-in-the-atlas), turn **See more in the atlas** on first.
4. Copy the script with its **Copy** button, paste it into [Cloud Shell](https://shell.cloud.google.com/) and press Enter. It runs for a minute or two.
5. Paste its last line into **Provider** and press **Test**.

Where it says **Crewlet setup stopped**, the rest of that line says why and what to do. It stops before it changes anything in a project that runs something or has service accounts that Crewlet didn't make.

**Run the script again** whenever it changed: with another project or role, the atlas's account, or an update of this module that says so. It brings everything it makes up to date and leaves alone what is yours.

### What the script makes

| | Where | What it is for |
|---|---|---|
| `crewlet-provisioner` | the identity project | The one account that Crewlet acts as. It makes the agents' accounts and gives them roles. It may also turn on an API there, for the module's other products |
| The pool `crewlet` with the provider `crewlet-engine` | the identity project | Trusts what this connection signs |
| Four conditions on `crewlet-provisioner`'s **Project IAM Admin** | each project | What Crewlet may give and take there: the roles of each of the three levels, and those under **Roles agents may ask for** |
| The role `crewletOperator` | each project | Restart and scale, and nothing else |
| `crewlet-atlas` and the role `crewletAtlasReader` | the identity project and each project | List what a project runs, where you turned that on |

**The conditions are what holds Crewlet.** Google refuses it any other role on your projects, whatever it asks for. Crewlet reads a project's whole allow policy to change its own lines in it, so it sees who else has access.

**The test** signs in and looks at all of it, and changes nothing. Where Google doesn't let Crewlet in, it says why and what to do: the provider isn't there or is off, it belongs to another project or has another key, the account or the project is gone, or an API is off. A project that isn't set up to the letter is not offered to agents, and the test says what it lacks.

### A project of somebody else's

An Owner of a project who has no part in the identity project can prepare it with this. Put your identity project in `PROV`, their project after `for P in`, and what roles agents may ask for there in `GRANTS`, which may be empty:

```sh
(
set -uo pipefail
export CLOUDSDK_CORE_DISABLE_PROMPTS=1
DIR="$(mktemp -d)"
trap 'rm -rf "$DIR"' EXIT
stop() { echo "Crewlet setup stopped: $*" >&2; exit 1; }
fail() { stop "could not $*"; }
# Google can take a minute or two to know a new service account, so a grant that names one is
# tried for up to three.
grant() {
  local OUT
  for _ in $(seq 18); do
    OUT="$("$@" 2>&1)" && return 0
    case "$OUT" in *"does not exist"*) sleep 10 ;; *) break ;; esac
  done
  echo "$OUT" >&2
  return 1
}
# custom makes a project's own role, or brings it back to what it should allow.
custom() {
  if gcloud iam roles describe "$2" --project="$1" >/dev/null 2>&1; then
    gcloud iam roles update "$2" --project="$1" --permissions="$5" --format=none
  else
    gcloud iam roles create "$2" --project="$1" --title="$3" --description="$4" --stage=GA --permissions="$5" --format=none
  fi
}

PROV=crewlet-provisioner@crewlet-acme-4821.iam.gserviceaccount.com

# only lets the provisioner change who has these roles on a project, and no other role. What an
# earlier run said under the same title goes, and with no roles there is none.
only() {
  local P="$1" TITLE="$2" ABOUT="$3" ROLES="$4" IS="" OLD
  local ADMIN=(--member="serviceAccount:$PROV" --role=roles/resourcemanager.projectIamAdmin --condition-from-file="$DIR/condition.yaml" --format=none)
  condition() { printf 'title: %s\ndescription: %s\nexpression: "%s"\n' "$TITLE" "$ABOUT" "$1" > "$DIR/condition.yaml"; }
  if [ -n "$ROLES" ]; then
    IS="api.getAttribute('iam.googleapis.com/modifiedGrantsByRole', []).hasOnly([$ROLES])"
    condition "$IS"
    grant gcloud projects add-iam-policy-binding "$P" "${ADMIN[@]}" || return 1
  fi
  gcloud projects get-iam-policy "$P" --flatten=bindings --filter="bindings.condition.title=\"$TITLE\"" \
    --format='value(bindings.condition.expression)' > "$DIR/conditions" || return 1
  while IFS= read -r OLD <&3; do
    if [ -n "$OLD" ] && [ "$OLD" != "$IS" ]; then
      condition "$OLD"
      gcloud projects remove-iam-policy-binding "$P" "${ADMIN[@]}" || return 1
    fi
  done 3< "$DIR/conditions"
}
# prepare lets agents be given a project: what each level adds is a list of its own that Crewlet
# may change there, and so are the roles that agents may ask for.
prepare() {
  gcloud services enable cloudresourcemanager.googleapis.com --project="$1" --format=none &&
    custom "$1" crewletOperator "Crewlet Operator" \
      "Restart and scale only, for Crewlet agents at the Operator level. Do not add permissions." "$OPERATOR" &&
    only "$1" "Crewlet Viewer roles only" "Crewlet may grant or revoke only the roles of the Viewer level." \
      "'roles/browser', 'roles/cloudsql.viewer', 'roles/compute.viewer', 'roles/container.viewer', 'roles/dns.reader', 'roles/logging.viewer', 'roles/mcp.toolUser', 'roles/monitoring.viewer', 'roles/run.viewer', 'roles/storage.bucketViewer'" &&
    only "$1" "Crewlet Operator roles only" "Crewlet may grant or revoke only the roles that the Operator level adds." \
      "'roles/monitoring.editor', 'roles/run.jobsExecutor', 'roles/storage.objectUser', 'projects/$1/roles/crewletOperator'" &&
    only "$1" "Crewlet Administer roles only" "Crewlet may grant or revoke only the roles that the Administer level adds." \
      "'roles/cloudsql.admin', 'roles/compute.instanceAdmin.v1', 'roles/compute.networkAdmin', 'roles/compute.securityAdmin', 'roles/container.clusterAdmin', 'roles/dns.admin', 'roles/storage.admin'" &&
    only "$1" "Crewlet grants list" "Crewlet may grant or revoke only these roles, one agent at a time, on request." "$GRANTS" &&
    for ROLE in roles/serviceusage.serviceUsageViewer roles/iam.roleViewer; do
      grant gcloud projects add-iam-policy-binding "$1" --member="serviceAccount:$PROV" \
        --role="$ROLE" --condition=None --format=none || return 1
    done
}
OPERATOR=cloudsql.instances.restart,compute.instanceGroupManagers.update,compute.instances.reset,compute.instances.resume,compute.instances.start,compute.instances.stop,compute.instances.suspend,container.deployments.updateScale,container.pods.delete,container.pods.evict,container.replicaSets.updateScale,container.statefulSets.updateScale
GRANTS="'roles/pubsub.editor'"
for P in acme-prod; do
  prepare "$P" && echo "Agents may use $P" >&2 ||
    echo "$P could not be prepared (Google says why above): an Owner of $P can run this again" >&2
done
)
```

## Turn an agent on

Choose its level and its projects. Everything else is done for you.

| Level | Google's roles, on each of its projects |
|---|---|
| Viewer | Browser, Cloud SQL Viewer, Compute Viewer, Kubernetes Engine Viewer, DNS Reader, Logs Viewer, MCP Tool User, Monitoring Viewer, Cloud Run Viewer, Storage Bucket Viewer |
| Operator | Viewer's, and Monitoring Editor, Cloud Run Jobs Executor, Storage Object User and Crewlet Operator |
| Administer | Operator's, and Cloud SQL Admin, Compute Instance Admin (v1), Compute Network Admin, Compute Security Admin, Kubernetes Engine Cluster Admin, DNS Administrator, Storage Admin |

- **Cloud Run Viewer reads a service's environment variables.** Keep secrets in Secret Manager.
- **Operator reads and writes every object** in the project's buckets. Keep Terraform's state and exported keys out of the projects that agents work in.
- **What Administer leaves outlives its token**: SSH keys and startup scripts, database users and certificates, and the policies of buckets and DNS zones. Look for them when you take the level away.
- **No agent can**, whatever its level: act as another account or make a key, give access to a project, read a secret, or touch billing. No level writes objects inside a Kubernetes cluster, beyond deleting pods and scaling, since that could run as any account bound there. Bind an agent's account to a role of the cluster yourself if it should.
- **Google changes its roles.** Crewlet reads what each one allows, and closes a level whose roles allow more than it may.

The account is `ca-` and the agent's short name, and says `Made by Crewlet for its agent` and its handle. Crewlet knows it by its unique ID. It takes none for an agent's by its name.

Later:

- **Another level, or other projects.** Google takes up to 10 minutes to apply a role, and mostly one or two.
- **Turned off.** The account is turned off first, which stops the agent at once, and then its roles are taken away. The account stays, so the audit logs go on naming it. One that somebody turned off at Google is not turned on again unasked.
- **Removed.** The account is deleted.
- **Changed at Google.** A role that Crewlet may give is put right. Any other one is not Crewlet's to take: the agent's row names it.
- **Disconnected.** The agents' accounts are deleted. What the script made is yours: delete the identity project, and on each other project the bindings of `crewlet-provisioner`.

A project has 100 service accounts unless you ask Google for more, and each agent takes one. An agent of Google's other products takes one more.

### One more role

An agent can also be given a single role beside its level, for a time or for good: `roles/pubsub.editor` for four hours, for example. When Google refuses it something, it can ask you for the role that it lacks. It can be given on a project only where **Roles agents may ask for** had it when the script last ran.

**No agent is ever given** a role that makes credentials, acts as somebody else, gives access or reads secrets. A project whose list has one is not offered to agents until it is gone.

## What an agent can do

`gcloud` in its box is signed in as the agent, with its first project as the default: `gcloud run services list` needs no option. It reads the next token by itself before the last one ends.

These servers of Google's work as the same account. Each has a switch in the connection's settings, for all agents:

| | What it is about |
|---|---|
| Cloud Monitoring | Metrics, alerting policies, dashboards and uptime checks |
| Cloud Logging | Log entries, log buckets and sinks |
| Compute Engine | VMs, disks, networks, firewall rules and load balancers |
| Kubernetes Engine | Clusters and node pools, and the workloads they run |
| Cloud Run | Services, revisions and jobs |
| Cloud SQL | Instances, databases and backups |
| Cloud Storage | Buckets and the objects in them |
| Resource Manager | Projects and folders, and their allow policies |

The box needs the [Google Cloud CLI](https://cloud.google.com/sdk/docs/install). Install it with a setup step of the sandbox, or in its image.

| It says | Do this |
|---|---|
| `403 PERMISSION_DENIED`, naming a permission | Choose a higher level for the agent, or give it the role that has the permission |
| `SERVICE_DISABLED` | The API is off in the project. Turn it on there |
| `do not belong to a permitted customer` | Your organization lets in no accounts from outside. Add the identity project's organization to `iam.allowedPolicyMemberDomains` |
| `gcloud: command not found` | Install it in the box |

## Your projects in the atlas

The atlas shows every project that Crewlet's provisioner can read, and what the APIs that are on there say it is used for. With **See more in the atlas** on, and the script run again, it also lists what each project runs. An account of its own searches that in Cloud Asset Inventory, and can do nothing else:

| At Google | In the atlas |
|---|---|
| Compute Engine instance | A server: its name, region and addresses |
| Cloud SQL, Memorystore for Redis, AlloyDB, Spanner | A database: its name, region and, but for Cloud SQL, its engine |
| Cloud Run service or function | Something that runs on the project: its name |
| Cloud Storage bucket | A bucket: its name and location |
| Pub/Sub topic | A queue: its name |

It asks for no configuration, label, description, environment or data. To undo it, turn it off and delete `crewlet-atlas` in the identity project.

## A check

An agent can have Crewlet wait until an API is on, or off, in one of the projects (`api_enabled`).

## Google's other products

Each is a product of its own on the same page: connect Google Cloud first, then the product. Its agents don't need anything on your Google Cloud projects.

**In AdMob and AdSense one person signs in for the company**, since Google lets no service account in there: [AdMob's section](#admob) says how. What follows is about the others.

An agent signs in to all of these as one Google account, `cg-` and its short name, which is in the identity project and says `Made by Crewlet for its agent` and its handle. It is not the account that it has for Google Cloud. The first of the products that you turn the agent on for makes it. It is turned off once the agent is on at none of them, and deleted once none has it. No key is made here either: the engine signs in as it for an hour at a time, with the least that each call needs.

**A person adds the account at Google**, since none of these lets an app do that with what Crewlet has. The **Agents** tab says which account, where, and as what. Crewlet looks again by itself. In [Google Analytics](#google-analytics) and [Google Play](#google-play) an administrator can sign in once instead, and Crewlet adds it.

Crewlet turns the products' APIs on in the identity project, and makes one more account there, `crewlet-reader`, which says `Made by Crewlet to read for the company.` Add it as well and the form lists what there is to choose from. Without it you type that.

### AdMob

**Every agent works as the person who signed in.** Crewlet holds each agent to its own publisher accounts before a call goes out, wherever an ID stands in it.

1. **Connect Google Cloud first**, the setup script too, since Crewlet turns the AdMob API on in the identity project.
2. In the identity project, open [Google Auth Platform](https://console.cloud.google.com/auth/clients) and make an OAuth client of the type **Web application**. The redirect URI that it needs stands on Google Cloud's form, above the Client ID. It has to be of this project, because Google counts Crewlet's calls for the client's project.
3. Make the app **Internal** where the person who signs in is in your Google Workspace. Otherwise publish it: Google ends the sign-in of an app in **Testing** after seven days.
4. Give the client's ID and secret on Google Cloud's page, and save AdMob's form.
5. **Sign in with Google** as an Administrator or a Manager of your AdMob account. The first level that changes anything needs one more permission, so sign in again once you give an agent that.

Name your publisher accounts on the form, and agents can be given no others.

| Level | What the agent can do |
|---|---|
| Read | Read apps, ad units, mediation and the three reports: of the network, of mediation, and of campaigns |
| Operate | All that, and add apps and ad units, map them to other networks, and change mediation groups and experiments |
| Administer | All that, and ask you to link an app to its store, to remove a mediation line, or to end an experiment with its treatment |

- **Those three can't be undone**, so an administrator is asked. The rest is made at once. Nothing in AdMob spends money, though a line that is off or has another eCPM changes what you earn.
- **Google opens ten of the nineteen methods to some companies alone**: all that change something, and those that list mediation groups and mappings. Ask your account manager at Google for them. An agent that is refused one is told so.
- **Keys of other networks**: what an ad unit is mapped with is taken out of every answer. An administrator reads only the names of the values, and the request itself has them.
- **Reports** count days in the account's time zone, and say the currency and what Google warns about. Earnings are estimates.

### AdSense

It works as AdMob does: Google Cloud first, one person who signs in for the company, and the same OAuth client with the same redirect URI. Each of the two has its own sign-in, though. That person is an **Administrator** or a **Standard user** of your AdSense account. Crewlet turns on the AdSense Management API in the identity project.

| Level | What the agent can do |
|---|---|
| Read | Read sites, ad clients, ad units, channels, alerts, policy issues, payments, ad code, and every report |
| Operate | All that, and create, rename and archive ad units, and look after custom channels. It asks you before visitors see an ad unit's new size or type, and before Google reviews a platform's site |
| Administer | All that, and ask you to delete a custom channel. At a platform also to open and close its accounts, to add and remove their sites, and to move a site to another group |

- **Google opens every change to some companies alone**, mostly platforms, and all of its Platform API too. Ask your account manager at Google for it. An agent that is refused one is told so.
- **At a platform** an agent that has the platform's own account reaches the accounts under it. A site's move shows what both groups are paid.
- **One method isn't offered**: the one that tells Google who signed up at your platform. It takes a person's email and address, which your own server has.
- **An archived ad unit still shows ads** wherever a page carries its code. AdSense only hides it from its lists.
- **Reports** count days in the account's time zone, and reach back three years. Earnings are estimates.

### Google Ads

| Level | At Google | What the agent can do |
|---|---|---|
| Read | Read-only | Run every query and report, forecasts and keyword ideas among them |
| Operate | Standard | All that, pause and lower at once, and ask before anything costs more or customers see it |
| Administer | Standard, or Admin to change users, links and billing | All that, and ask you to remove things and to change who has access |

- **What a change comes to is judged by what is there now.** Crewlet reads it first. A pause, a lower bid or budget and a new negative keyword are made at once. A higher budget or bid, a wider target and whatever is turned on can cost more, so an administrator is asked, with what there is now and what there would be. What Google won't show counts as the highest it can be.
- **What can cost more is held to your spending limits**, which you set for each ad account under **Spending limits**: what one change may add to a day, and what a day may come to. The day is the ad account's own, by its time zone. A budget that two campaigns share counts once, and what is left of a campaign's total is spread over the whole days that it still shows ads on, by its start, its end and its schedule. So less time for a total budget is a higher day, and an administrator is asked. What a change adds is the most that it can come to by the time they have read it, since the ads go on spending. An ad account without limits spends nothing more.
- **An agent reaches its own ad accounts and no others**, even where somebody added its account to a manager above more. All that a call names in its body has to be in the ad account that it acts in.
- **A manager account is found by itself.** Add the agent's account to the manager once, and it reaches the ad accounts below. Crewlet finds the way and remembers it for an hour. No manager's number is typed anywhere.
- **A removal can't be undone at Google**, and the question says so. One call can't both remove something and cost more: the agent makes two of it, so that the limits hold for the second.
- **No developer token is needed.** Google counts the calls of your identity project, with the access that you apply for there: 2,880 operations a day with Explorer and 15,000 with Basic.
- **A video can't be uploaded**, and a call that only tries a change is refused, since a change is looked at first anyway.

### Google Analytics

| Level | At Google | What the agent can do |
|---|---|---|
| Read | Viewer | Run every report and read every setting |
| Marketer | Marketer | All that, and change audiences, key events, annotations, attribution and event create rules |
| Operate | Editor | All that, and change properties, data streams and custom definitions |
| Administer | Editor, or Administrator to change access | All that, and ask you about access, links to other products, how long data is kept, and whatever can't be undone |

**Sign in with Google** on this product's form as an Administrator, and Crewlet does a person's part itself: it adds an agent's account to its properties with the role in the table, changes the role with the level, and takes the account out where the agent no longer has the property or is turned off. First give Google Cloud's page the ID and secret of the OAuth client that [AdMob's section](#admob) says how to make, in steps 2 and 3. One client, with one redirect URI, serves all of these products. This sign-in may look after users alone, and no agent's call is made with it.

- **Marketer is a person's to give all the same**: Google's API can't. So is whatever Google doesn't let the one who signed in do, and the agent's row says it in Google's words.
- **What a role hides stays hidden.** Google's **No Cost Metrics** and **No Revenue Metrics** stay beside any role that Crewlet gives.
- **A role that an account has by the whole Analytics account** isn't changed or taken away, since it is about more than the agent's properties.
- **Without that sign-in** Google doesn't show which role an account has. Crewlet sees which properties an agent reaches, and holds the agent to its level itself. A new level is a sentence for you to act on, and nothing waits for it.
- **An agent reaches its own properties and no others**, even where somebody added its account to more. That holds for what a call names in its body too, such as an audience or a property that a roll-up takes in. An account is the agent's to read where all of its properties are.
- **Secrets stay at Google.** The secret of a data stream for the Measurement Protocol is taken out of every answer, so an agent can make one and can't send events with it.
- **Reports** say the property's time zone and currency, whether Google held rows back or sampled, and what is left of Google's quota for the property.

### Google Play

| Level | In Play Console | What the agent can do |
|---|---|---|
| Read | View app information | Read reviews, listings, tracks, vitals and the monthly reports of its apps |
| Operate | Also Reply to reviews, Manage store presence, Release to testing tracks, Manage testing tracks and Release to production | All that, halt a rollout, make drafts and change who tests. It asks you before customers or testers see anything: a release, a reply, a listing, a price |
| Administer | Also View financial data and Manage orders and subscriptions, or Admin to change users | All that, and ask you about refunds, buyers' subscriptions, deleted products, taxes, signing keys and users |

**Name your developer account and sign in with Google** on this product's form, as the account's owner or an admin, and Crewlet does a person's part itself: it invites an agent's account for its apps with the permissions in the table, changes them with the level, and takes them away where the agent no longer has the app or is turned off. First give Google Cloud's page the ID and secret of the OAuth client that [AdMob's section](#admob) says how to make, in steps 2 and 3. One client, with one redirect URI, serves all of these products. Google has no narrower sign-in for users, so this one could do whatever that person may at Google Play. Crewlet finds agents' accounts among the users with it, changes those, and does nothing else.

- **A permission that no level has stays**, such as **Manage policy declarations**. So does **Admin** at Administer, which a person gives. What an account may do with every app isn't changed either.
- **An access that has expired stays expired**, since somebody set that date. The agent's row says so.
- **Without that sign-in** Google doesn't show what an account may do. Crewlet sees which apps an agent reaches, and holds the agent to its level itself.
- **A change is one edit.** Crewlet opens it, makes up to ten changes in it and commits it, which sends them to Google's review where there is one. If Google refuses any of them, the edit is thrown away and nothing has changed.
- **What Google is reviewing stays in review.** Until that is over it takes no other change of the app, not even a halt. The agent can take the review back and send all of it again, which an administrator is always asked about.
- **What is there now is read in one edit, and the change is made in the next.** So what somebody changes in the second between them isn't seen, and the agent's track, listing or product takes its place.
- **A release is sent alone**, as in Google's examples, and everyone keeps the completed one before it. Google doesn't say whether a draft, a halted release or another rollout on the same track stays. So where there is one, the administrator reads which.
- **Google keeps one edit for each user of an app.** An agent that reads an app while a change of its own is being sent can end that change. Nothing is changed then, and it is told so.
- **An agent reaches its own apps and no others**, even where somebody invited its account to more. To look after users it needs all of them, and the developer account named on the form.
- **A refund counts towards no spending limit.** The administrator reads what the buyer paid.
- **Several products or prices in one call** aren't read first. An administrator is asked, and sees the new values alone.
- **Files**: a build has up to 64 MiB, and a picture 15. A larger bundle goes up with Google's own tools, and the agent releases it.
- **Reports** are in a bucket of Google's that you name on the form, and `crewlet-reader` reads it. Sales and earnings are of the whole developer account, so they take Administer and all of your apps. One of more than 8 MiB is refused with its size.
- **Two methods aren't offered**, `generatedapks.download` and `systemapks.variants.download`, since a tool can't hand over a file.
- **Three things nobody knows until it is tried with a real account**: how Google says that an edit has ended, whether a commit also sends what a person has saved in Play Console and not sent for review yet, and whether Google takes a new user with no permission at all for the moment before its first app is added.

### Search Console

| Level | At Google | What the agent can do |
|---|---|---|
| Read | Restricted user | Read search performance, sitemaps and how Google has a page |
| Operate | Full user | All that, and submit and remove sitemaps. As an owner also tell Google about new pages |
| Administer | Owner | All that, and ask you to verify a property, to change who owns it, or to remove it |

- **Telling Google about a page** is for pages with a job posting or a live stream alone: that is Google's rule for its Indexing API. The agent is told so, and Crewlet doesn't open the page to see.
- **An agent can become an owner** of a property that it can prove: it gets a token, puts it on the site or in its DNS, and an administrator allows the last step.

### What is asked first

A change that somebody can take back and that costs nothing more is made at once and written down. An administrator is asked about the rest, with what there is now and what there would be: what spends, what customers read, who has access, a link to another product, how long data is kept, and whatever is deleted or archived. `operations` tells the agent which is which, for every method of these APIs.

**Google's own MCP servers for Google Ads and Google Analytics** (`google-ads-mcp`, `analytics-mcp` and `google-analytics-mcp`) reach the same accounts and ask nobody. So Crewlet refuses to have one of them in the company beside the product.

## What it does not do

- **No events.** An alert wakes nobody by itself. An agent reads Cloud Monitoring when it is asked to.
- **No deploys as a workload.** A revision or a VM that runs as a service account needs Service Account User on that account, which Crewlet never gives. Give it to the agent's account yourself, on that one account.
- **No billing.** No level reads costs or budgets.
