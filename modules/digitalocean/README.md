# DigitalOcean

Each agent has a **personal access token of its own** in your team at [DigitalOcean](https://www.digitalocean.com), with the scopes of the level you choose. With `doctl` in its box and DigitalOcean's own MCP server, it reads Droplets, volumes, networking, DNS, databases, Kubernetes clusters, apps and monitoring and, where its level allows, creates, changes and deletes them.

DigitalOcean lets only a person make a token, so you make each one and paste it. The module proves what the token may do before it is saved, and on every pass after that. Crewlet ends it at DigitalOcean when you turn the agent off or give it another.

**Nobody has tried this version with a real team yet.** It is tested against a stand-in for DigitalOcean. If something works otherwise, please [say so](https://github.com/crewlet/integrations/issues).

## Connect

You need the **team**: its name as the control panel's team menu shows it. Where two of your teams have one name, take the **Team ID** from **Settings > Team**. The first agent's token shows whether it is right.

## Turn an agent on

1. In the control panel's team menu, switch to the team. Open **API > Tokens > Generate New Token**.
2. Name it `crewlet-` and the agent's handle, and choose the longest expiration your policy allows. When it ends, the agent's row asks for another.
3. Choose **Custom Scopes**, and tick the scopes that the form lists for the agent's level.
4. Press **Generate Token**. Where DigitalOcean shows **Required scopes**, choose **Add scopes and continue**. It shows the token once.
5. Paste it for the agent and press **Test**.

| Level | What it can do |
|---|---|
| Read | Read Droplets, volumes, snapshots, networking, DNS, databases, Kubernetes clusters, apps, monitoring and projects |
| Operate | Read, and create, change and delete all of them but projects |
| Administer | Operate, and download the credentials of clusters, read database passwords and open consoles on Droplets and apps |

**What Administer opens outlives the token.** A cluster's credentials, a database password and an open console work on after the token has ended. Change them when you take the level away.

A token is refused where it was made in another team, where it lacks a scope of its level or has one of a higher level, and where another agent has it. It is refused at every level with **Full Access** or **Read Only**, and with a scope for billing, stored secrets, the container registry, Spaces keys, SSH keys, inference tokens, or the team's members and roles.

Later:

- **Another level, or a new token.** Nobody can change a token's scopes, so make another one and paste it. Crewlet then ends the old one.
- **Turned off.** The agent loses its token at once, and Crewlet ends it at DigitalOcean. Where DigitalOcean can't be reached, Crewlet tries again until it is done.
- **Disconnected.** Crewlet ends every agent's token. If DigitalOcean can't be reached then, delete them there: they are named `crewlet-`.

### How a token's scopes are proven

A token can't read what it may do. So the module sends some forty requests that can change nothing: a list of one row for what it may read and, for what it may change, a request that DigitalOcean always refuses, such as to delete Droplet 0. A token without the scope gets a `403`, and one with it a `404` or a `422`. The engine sends these requests and no other of their kind: `module.yaml` has each of them to the letter.

For a few scopes DigitalOcean has no such request (`spaces:read`, `spaces:update`, `droplet:admin`, `team_membership:read`, `role_management:read`), and each other write is proven by one of its kind. So tick what the form lists, and no more.

## What an agent can do

**The MCP server.** Each agent has DigitalOcean's own, `mcp.digitalocean.com`, which signs in with the agent's token. It finds and calls the tools of every DigitalOcean product.

**doctl.** Its box has the token as `DIGITALOCEAN_ACCESS_TOKEN`, which `doctl` reads without `doctl auth init`. Install `doctl` with a setup step of the sandbox:

```yaml
providers:
  sandbox:
    setup:
      - name: doctl
        files:
          .profile: |
            export PATH="$HOME/.local/bin:$PATH"
        commands:
          - |
            set -eu
            version=2.1.0; arch=$(dpkg --print-architecture)
            file="doctl-${version}-linux-${arch}.tar.gz"
            from="https://github.com/digitalocean/doctl/releases/download/v${version}"
            cd "$(mktemp -d)"
            curl -fsSL --retry 5 -o "$file" "$from/$file"
            curl -fsSL --retry 5 -o sums.txt "$from/doctl-${version}-checksums.sha256"
            grep " ${file}\$" sums.txt | sha256sum -c -
            tar -xzf "$file" doctl
            mkdir -p "$HOME/.local/bin" && mv doctl "$HOME/.local/bin/doctl"
```

| It says | Do this |
|---|---|
| `Unable to authenticate you`, or 401 | The token has ended: paste another one on the agent's row |
| `You are not authorized to perform this operation`, or 403 | Choose a higher level for the agent, and paste a token for it |
| `doctl: command not found` | Add the setup step above |

## Your team in the atlas

Optional. Make one more token, named `crewlet-atlas`, with **Custom Scopes** and these eight, and paste it under **Token for the atlas**:

| Scope | What the atlas shows with it |
|---|---|
| `account:read` | The team. Without it the token is refused |
| `droplet:read` | Each Droplet as a server: its name, region and addresses |
| `kubernetes:read` | Each cluster as a server: its name and region |
| `database:read` | Each managed database, and Kafka as a queue: its name, engine, version and region |
| `load_balancer:read` | Each load balancer as a server: its name, region and addresses |
| `domain:read` | Each domain, and what its A, AAAA and CNAME records point at |
| `app:read` | Each app as a service: its addresses, the repositories it is built from and the databases it keeps its data in |
| `project:read` | Each Spaces bucket, by its name |

It never reads a password, a connection, an environment variable or a record of another type. Without a scope the atlas leaves that part out and says which scope it needs.

**A token that can change something is refused**, and so is one that can read billing or a secret. The atlas then reads nothing until you paste another.

## Pages at DigitalOcean

Ask Crewlet can send a person to the control panel, its projects, the team, the tokens and the account's security page.

## What it does not do

- **No events.** An alert at DigitalOcean wakes nobody by itself. An agent reads alerts and metrics when it is asked to.
- **No objects in Spaces.** They need a Spaces key, which no level can make. An agent can manage the buckets.
- **DigitalOcean names the person, not the agent.** A token acts as whoever made it, also in the team's audit history. Crewlet's own history says which agent did what.
