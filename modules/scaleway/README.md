# Scaleway

Each agent has an **IAM application of its own** in your Organization at [Scaleway](https://www.scaleway.com), with one policy that gives it a level in the projects you choose, and one API key. With the `scw` CLI in its box it reads servers, storage, networks, DNS and databases and, where its level allows, changes them.

Crewlet makes each application, policy and key, renews the key before it ends, and deletes all three when you turn the agent off. You make one API key that lets it do so.

**Nobody has tried this version with a real Organization yet.** It is tested against what Scaleway documents. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

1. In the Scaleway console, open [IAM > Applications](https://console.scaleway.com/iam/applications) and create an application named `crewlet-provisioner`. An application goes on working when the person who made it leaves.
2. Open [Policies](https://console.scaleway.com/iam/policies) and create a policy for it, with one rule whose scope is the **Organization** and these permission sets:

   | Permission set | What it is for |
   |---|---|
   | IAMApplicationManager | To make and delete the agents' applications and keys |
   | IAMPolicyManager | To write each agent's policy |
   | ProjectReadOnly | To list the projects that an agent may be given |

3. To [see more in the atlas](#your-projects-in-the-atlas), add a rule for all current and future projects with any of its read-only sets.
4. Open [API keys](https://console.scaleway.com/iam/api-keys) and generate a key for the application, with an end. Scaleway shows the secret key once.
5. Paste the **Organization ID**, the **access key** and the **secret key**, and press **Test**.

**This key is an administrator's.** Whoever may write policies may give any application anything, and Scaleway has no condition that would keep it to the agents'. So:

- **Give it an end, and replace it before that.** Nobody can change the end of a key later. Until a new one is pasted no agent can be turned on, changed or renewed.
- **Hold it to Crewlet's address** where that is a fixed one: add the condition `request.ip == "203.0.113.7"` to each rule of its policy, with your address. A condition on the resource doesn't work, and the test refuses it.

The test refuses the key of a user or of another Organization, and one without a set it needs. It says where the key holds more than it needs.

## Turn an agent on

Choose its level and at least one project. Everything else is done for you.

| Level | What it can do in its projects |
|---|---|
| Read | Read servers, disks, bucket settings and object names, Load Balancers, networks, IP addresses, DNS zones, databases, Redis clusters, registries and Cockpit |
| Operate | Read, and start and stop servers, change security groups, flexible IPs, private NICs and placement groups, and manage Load Balancers, private networks, VPCs, gateways, IP addresses and Grafana dashboards |
| Administer | Operate, and create, change and delete servers, disks, databases, Redis clusters, Kubernetes clusters and registry images |

Each level also reads the Organization's projects, quotas and audit trail.

- **Read can read a server's user data.** Keep secrets out of cloud-init scripts.
- **What Administer opens outlives the key.** A server's SSH keys and startup scripts, a copied disk, a database user, a cluster's kubeconfig and a public image work on after the agent has lost its level. Change them when you take the level away.
- **A key's default project** is the agent's first project by ID.

Later:

- **Another level, other projects.** Crewlet changes the policy. The key stays.
- **Its key.** It ends after 90 days. Crewlet makes the next one before that and then deletes the old one, and also does so when you press **Rotate**. If your Organization lets no key live for 90 days, the agent's row says so: raise the limit under **Organization > Security**.
- **Turned off.** Its keys, policy and application are deleted. Turned on again, it gets new ones.
- **Changed at Scaleway.** Rules that somebody changed are put back. An agent whose policy somebody deleted is off, until you turn it on again here. A policy or a key that somebody added to its application stays, and the integration's page names it.
- **Disconnected.** The agents' applications are deleted. `crewlet-provisioner` is yours: delete it at Scaleway.

A new Organization may have 100 applications, 100 keys and 50 policies. Each agent takes one of each. Scaleway raises a [quota](https://console.scaleway.com/organization/quotas) when asked.

### One more permission

An agent can also be given a single permission set beside its level, for a time or for good, in its own projects or in others: `KubernetesFullAccess` for four hours, for example. When Scaleway refuses an agent something, it can ask you for the set it lacks.

**No agent is ever given** a set for IAM, billing, the Organization's or its projects' management, secrets, encryption keys, SSH keys, objects in a bucket, a bucket's policy, changes to DNS, all of Cockpit, a cluster's `system:masters`, or all products at once.

**`ObjectStorageBucketsWrite` is given for 4 hours at most.** It is the least that changes who may list a bucket, and much more than that: in every bucket of its projects it can let anyone read the list or write objects, and it can set rules that delete objects. It reads no object. Scaleway's audit trail doesn't cover Object Storage, so nothing says afterwards what was done with it. A bucket that has a bucket policy answers only those the policy names, whatever the agent holds.

## What an agent can do

Its box has its key as `SCW_ACCESS_KEY` and `SCW_SECRET_KEY`, with `SCW_DEFAULT_ORGANIZATION_ID` and `SCW_DEFAULT_PROJECT_ID`, all of which `scw` reads by itself. A command for another project names it with `project-id=`. Install `scw` with a setup step of the sandbox:

```yaml
providers:
  sandbox:
    setup:
      - name: scw
        files:
          .profile: |
            export PATH="$HOME/.local/bin:$PATH"
        commands:
          - |
            set -eu
            version=2.69.0; arch=$(dpkg --print-architecture)
            file="scaleway-cli_${version}_linux_${arch}"
            from="https://github.com/scaleway/scaleway-cli/releases/download/v${version}"
            cd "$(mktemp -d)"
            curl -fsSL --retry 5 -o "$file" "$from/$file"
            curl -fsSL --retry 5 -o sums.txt "$from/SHA256SUMS"
            grep " ${file}\$" sums.txt | sha256sum -c -
            mkdir -p "$HOME/.local/bin" && install -m 0755 "$file" "$HOME/.local/bin/scw"
```

`scw` works in Paris (`fr-par`, `fr-par-1`) unless a command says otherwise, or the agent's box has `SCW_DEFAULT_REGION` and `SCW_DEFAULT_ZONE`.

| It says | Do this |
|---|---|
| `insufficient permissions`, or 403 `permissions_denied` | Choose a higher level for the agent, add the project, or give it the set |
| `AccessDenied` from Object Storage | The same. If the bucket has a bucket policy, only a person can change that |
| `authentication is denied`, or 401 | Its key was deleted at Scaleway. Crewlet makes another one on its next pass |
| `scw: command not found` | Add the setup step above |

## Your projects in the atlas

The atlas shows each project as an account. With more read-only sets in the policy of `crewlet-provisioner`, in a rule for all current and future projects, it also shows what they hold:

| Permission set | What the atlas shows with it |
|---|---|
| `InstancesReadOnly` | Each Instance as a server: its name, zone and addresses |
| `KubernetesReadOnly` | Each cluster as a server: its name and region |
| `LoadBalancersReadOnly` | Each Load Balancer as a server: its name, zone and addresses |
| `RelationalDatabasesReadOnly` | Each managed database: its name, region, engine and version |
| `RedisReadOnly` | Each Redis cluster: its name, zone and version |
| `ObjectStorageBucketsRead` | Each bucket in Paris, Amsterdam and Warsaw: its name and region, and no object |
| `DomainsDNSReadOnly` | Each DNS zone, and what its A, AAAA and CNAME records point at |
| `ContainersReadOnly` | Each Serverless Container, by its name |
| `FunctionsReadOnly` | Each Serverless Function, by its name |

Without a set the atlas leaves that part out and says which one it needs.

It never reads an environment variable, a user, a password, a kubeconfig, user data or a record of another type. Each of these sets does let the key read more than the atlas asks for: a server's user data, for example, or a container's plain environment variables. Leave out what you don't want this key to reach.

## Pages at Scaleway

Ask Crewlet can send a person to the console, the Organization's settings, projects, quotas and security, and the applications, policies and API keys of IAM.

## What it does not do

- **No events.** An alert at Scaleway wakes nobody by itself. An agent reads Cockpit when it is asked to.
- **No objects, secrets or changes to DNS.** No level and no single permission reaches them.
