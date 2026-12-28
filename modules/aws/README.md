# AWS

Each agent has an **IAM role of its own** in your [AWS](https://aws.amazon.com) account, at the level you choose, and signs in to it for 15 minutes at a time. CloudTrail names the agent behind every call. With the `aws` CLI in its box, and through AWS's own MCP server, it reads your infrastructure and, where its level allows, changes it.

**No access key is stored.** Your account trusts a certificate authority that Crewlet makes for this connection, through IAM Roles Anywhere. The authority's key never leaves Crewlet, and one CloudFormation stack says what its certificates open.

**Nobody has tried this version with a real account yet.** It is tested against what AWS documents. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

You need an administrator of the account that the agents will work in.

1. Type a **Short name**, such as your company's, and choose the **Home Region**. The setup script is then written below.
2. To [see what the account runs in the atlas](#your-account-in-the-atlas), turn **See more in the atlas** on first.
3. Sign in to the account and open [CloudShell](https://console.aws.amazon.com/cloudshell/home) in the home Region.
4. Copy the script with its **Copy** button, paste it into CloudShell and press Enter. It writes the stack's template to a file, makes the stack, and prints the stack's output as its last line.
5. Paste that line into **Stack output** and press **Test**.

Where the script says **Failed to create/update the stack**, the stack's **Events** in CloudFormation say why. Delete a stack that is left in `ROLLBACK_COMPLETE` before you run it again. If you ran it in the wrong account, delete the stack `crewlet-<short name>` there, which takes everything it made with it.

**Run the script again** whenever it changed: after an update of this module that says so, or with other Regions, another short name or the atlas's role. It brings the stack up to date. Then paste the last line again.

### What the stack makes

| | Its name | What it is for |
|---|---|---|
| Trust anchor | `crewlet-<name>` | Trusts the certificates of this connection |
| Provisioner | `crewlet-<name>-provisioner` | Makes and changes the agents' roles, only inside the boundary. It can become none of them |
| Broker | `crewlet-<name>-broker` | Becomes one agent's role at a time, and does nothing else |
| Boundary | `crewlet-<name>-seat-boundary` | The most that any agent can ever do |
| Levels | `crewlet-<name>-level-read`, `-operate`, `-administer`, `-iam-read` | What each level gives |
| Atlas's role | `crewlet-<name>-atlas` | Lists what the account runs, where you turned that on |

The roles are under the path `/crewlet/<name>/` and the agents' under `/crewlet/<name>/seat/`. Each is tagged `crewlet:managed-by`, `crewlet:company` and, in the stack, `crewlet:stack-version`.

**The test** signs in, holds every policy and role of the stack to what the script makes, and tries each certificate on the roles it must not open. It changes nothing. When it says that something was changed, run the script again rather than mend it by hand. It also says how many IAM roles the account has, and warns when fewer than 20 are left.

## Turn an agent on

Choose its level. Everything else is done for you.

| Level | What it can do | What it can't |
|---|---|---|
| Read | Read EC2, networks, load balancers, Auto Scaling, ECS, EKS, RDS, Route 53 and CloudFront; metrics and CloudWatch Logs; the names of buckets and objects; the inventory and parameter names of Systems Manager; CloudTrail; and what ECR, ACM and KMS say of what they hold | Read an object, an item, a parameter's value or a secret. List Lambda functions, since AWS answers their environment with them |
| Operate | Read, and start, stop, restart and scale what exists; invoke functions; snapshot databases; read, write and delete S3 objects; clear CloudFront; change alarms and dashboards; read plain parameters | Create key pairs, change user data, passwords, policies, DNS, security groups or code |
| Administer | Operate, and manage those services whole | What no agent can |

**No agent can**, whatever its level: change IAM or pass a role, become another role or make another credential, read a secret's value, manage KMS keys, reach billing, the organization or the account's settings, give access to an EKS cluster, stop CloudTrail, or work outside your Regions. The boundary refuses it.

- **CloudWatch Logs are read at Read.** So is an instance's user data and a task definition's environment. Keep secrets out of all three.
- **What Administer leaves outlives its session**: key pairs, user data, database users, the policies of buckets and keys, function addresses, open security groups and shared snapshots. Look for them when you take the level away.
- **Acting as a workload needs your tag.** A shell or a command on an instance, a task that is run or entered, and a function's new code work under that workload's own role. Administer can do so only where you tagged the resource `crewlet:agent-access` = `administer`, and no agent can write that tag.
- **Let agents read IAM** gives every agent the account's users, roles and policies to read. It is off unless you turn it on.

Later:

- **Another level.** Policies are attached and detached on the same role. AWS takes about 2 minutes to apply that.
- **Turned off.** AWS's `AWSDenyAll` is attached first, which stops the agent within about 2 minutes, and then the rest is detached. The role stays, so CloudTrail goes on naming it. Turned on again, the agent has the same role.
- **Removed.** The role is deleted, which ends its sessions at once.
- **Changed in IAM.** A policy of AWS's that nobody gave here is detached. A policy of your own, an inline policy or another trust is something Crewlet may not touch: the agent's row names it, and says what to do.
- **Taken out of the boundary in IAM.** Then nothing holds what the role can do, and Crewlet can change nothing on it, since its own role works only inside the boundary. The agent goes on working with it until you turn it off. Then it signs in no more, and its last session ends within 15 minutes. The agent's row says what to do: set the role's permissions boundary to `crewlet-<name>-seat-boundary` again, or delete the role.
- **Disconnected.** The agents' roles are deleted. The stack is yours: delete `crewlet-<name>` in CloudFormation.

An account has 1,000 IAM roles unless you ask for more, and each agent takes one. A role holds 10 policies: at Administer with **Let agents read IAM**, four are taken.

### One more permission

An agent can also be given one of AWS's own policies beside its level, for a time or for good: `AmazonSQSFullAccess` for four hours, for example. When AWS refuses it something, it can ask you for the policy that it lacks.

**The boundary holds these too.** A policy gives nothing for a service that no level names, for what no agent can do, or in another Region.

**No agent is ever given** `AdministratorAccess` or `PowerUserAccess`, a policy for IAM, IAM Identity Center, the organization, the account, billing, Secrets Manager, KMS or CloudTrail, or one that is for a service of AWS's to act as itself.

## What an agent can do

Its box has the profile `crewlet` as the one in use, so a command needs no option: `aws ec2 describe-instances`. The CLI reads the next session by itself before the last one ends. AWS's MCP server is there as well and works as the same role, with the home Region unless the agent names another. AWS doesn't run it in GovCloud.

The box needs version 2 of the AWS CLI. Install it with a setup step of the sandbox:

```yaml
providers:
  sandbox:
    setup:
      - name: aws
        files:
          .profile: |
            export PATH="$HOME/.local/bin:$PATH"
        commands:
          - |
            set -eu
            cd "$(mktemp -d)"
            curl -fsSL --retry 5 -o aws.zip "https://awscli.amazonaws.com/awscli-exe-linux-$(uname -m).zip"
            unzip -q aws.zip
            ./aws/install --install-dir "$HOME/.local/aws-cli" --bin-dir "$HOME/.local/bin"
```

| It says | Do this |
|---|---|
| `AccessDenied`, `AccessDeniedException` or `UnauthorizedOperation` | Choose a higher level for the agent, or give it the policy. Where the message names a permissions boundary, no agent can do it |
| `explicit deny in a service control policy` | A policy of your organization's refuses it. Only its administrator can change that |
| `Unable to locate credentials` | The command names another profile. Leave `--profile` out |
| `aws: command not found` | Add the setup step above |

## Your account in the atlas

The atlas shows the account. With **See more in the atlas** on, and the script run again, it also lists what the account runs, in every Region that is on. A role of its own reads that, which can do nothing but these listings:

| AWS's name for it | What the atlas shows with it |
|---|---|
| `iam:ListAccountAliases` | The account's alias, as its name |
| `ec2:DescribeRegions`, `ec2:DescribeInstances` | Each instance as a server: its name, Region and addresses |
| `rds:DescribeDBInstances` | Each database: its name, Region, engine, version and port |
| `elasticloadbalancing:DescribeLoadBalancers` | Each application, network and gateway load balancer as a server: its name and Region |
| `sqs:ListQueues` | Each queue: its name and Region |
| `s3:ListAllMyBuckets` | Each bucket: its name and Region |
| `route53:ListHostedZones`, `route53:ListResourceRecordSets` | Each public DNS zone, and what its A, AAAA and CNAME records and its aliases point at |

It reads no tag but `Name`, no database's address or user, no private zone and no record of another type. Classic Load Balancers and Lambda functions are not listed.

Where a policy of your organization's closes a Region or a service to the role, the atlas keeps what it had of it and shows the rest. To undo it all, turn **See more in the atlas** off and run the script once more, which deletes the role.

## Pages at AWS

Ask Crewlet can send a person to the console, IAM, CloudFormation's stacks, CloudShell and the quotas of IAM.

## What it does not do

- **No events.** An alarm wakes nobody by itself. An agent reads CloudWatch when it is asked to.
- **One account.** Connect AWS once more, under another name, for another account.
- **One list of Regions**, for all agents.
