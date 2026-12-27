---
title: Authentication and roles
---

Dkron can require a username and password to use the web UI and the HTTP API. Each user has a role that limits what they can do. It is disabled by default.

## Enable it

Set these options on **every server**. A server without `auth` keeps serving its API without login.

```yaml
auth: true
```

```bash
export DKRON_AUTH_ADMIN_PASSWORD='a-long-password'
```

The first time the cluster starts without users, the leader creates a user called `admin` with that password. After that the option is ignored: change the password from the **Users** page of the web UI. Passwords must have between 8 and 72 bytes, admins can [raise the minimum](#security-settings).

There is no password reset, so keep a second admin user in case you lose the password of the first one.

## Roles

| Role | Permissions |
|------|-------------|
| `user` | See and use only the jobs of their teams, or shared with them. Read the cluster members |
| `admin` | See and use every job, and manage users, teams and notifications, read the audit log, pause and unpause new jobs, restore backups, make a node leave and read `/debug/vars` |

Users are stored in the cluster, replicated like jobs. The last admin can't be deleted or change role.

:::note
The previous `viewer` and `operator` roles are now `user`. After upgrading, those users see no jobs until an admin adds them to a team.
:::

## Teams and access to jobs

There are three levels of access to a job:

| Level | Permissions |
|-------|-------------|
| `view` | See the job, its configuration and its executions with their output |
| `run` | Also run it |
| `manage` | Also edit, enable, disable, share and delete it, and delete its executions |

A user gets access to a job in two ways, and the highest level wins:

* **The team of the job.** Admins create teams in the **Teams** page and give each member a level. It applies to all the jobs of the team.
* **The access list of the job.** Anyone who can manage the job can share it with other users and teams, in the **Access** section of its form. When it is shared with a team, each member is still limited to their level in that team.

Everything else about a job without access is hidden: it isn't in lists, executions, statistics or dependencies, and the API answers `404`.

* Users create jobs in the teams where they have the `manage` level. Jobs without a team, including the ones from before teams, are only visible to admins and to their access list.
* Statistics of users that aren't admins only count the executions in the [history](/docs/usage/job-history) of each job.
* Any user can read the names of the other users and teams, to share jobs with them.
* Names of jobs are unique in the cluster, so creating a job with the name of a hidden one fails.

### Executors only for admins

Jobs with the `shell`, `docker` and `python` executors can take control of the nodes, and `kubernetes` runs anything its account in the cluster allows, so by default only admins can create or edit them. Admins can change this list of executors in the **Security** page. The same applies to the `log_dir` option of the `files` processor. Other users can still run, disable or delete these jobs if they have access.

:::caution
Other executors also act from your nodes. For example, `http` can call internal services that users can't reach by themselves. Whoever can view a job sees its configuration, including the passwords in it.
:::

## Accounts and audit log

Users change their password and close all their sessions in **My account**.

After 10 wrong passwords for a user from the same address, that address can't log in as that user for 15 minutes. Admins can [change these limits](#security-settings). Each server counts its own attempts.

The **Audit log** page shows admins who logged in, and who changed, ran or deleted what. It keeps the last 5000 events. They are also written to the log of the server with the message `audit: Change by user`, send that log elsewhere to keep more.

If Dkron is behind a reverse proxy set `trusted-proxies` to its address. Otherwise all the users share the address of the proxy.

## Security settings

Admins change these in the **Security** page, or with `PUT /v1/security`. They apply to the whole cluster without a restart.

| Setting | Default | Limits |
|---------|---------|--------|
| Session length, for new logins | 24 hours | 1 to 720 |
| Wrong passwords allowed | 10 | 3 to 100 |
| Block time | 15 minutes | 1 to 1440 |
| Minimum length of new passwords | 8 | 8 to 72 |
| Executors only for admins | `shell`, `docker`, `kubernetes`, `python` | |

The page also shows if the server that answers protects its [connections with other nodes](#protect-the-connections-between-nodes), and when its certificate expires. Those options are read only, because nodes need them to start and to reach each other.

## Use the API

Log in to get a token, and send it in the `Authorization` header. Tokens last 24 hours by default. Changing the password of a user or deleting it revokes its tokens.

```bash
TOKEN=$(curl -s localhost:8080/v1/login \
  -d '{"username": "admin", "password": "a-long-password"}' | jq -r .token)

curl -H "Authorization: Bearer $TOKEN" localhost:8080/v1/jobs

# Create a user
curl -H "Authorization: Bearer $TOKEN" localhost:8080/v1/users \
  -d '{"username": "alice", "password": "another-password", "role": "user"}'

# Create a team. PUT /v1/teams/finance replaces the members
curl -H "Authorization: Bearer $TOKEN" localhost:8080/v1/teams \
  -d '{"name": "finance", "members": [{"username": "alice", "level": "manage"}]}'

# Create a job of the team, that the user bob can also run
curl -H "Authorization: Bearer $TOKEN" localhost:8080/v1/jobs -d '{
  "name": "report", "schedule": "@daily", "team": "finance",
  "access": [{"type": "user", "name": "bob", "level": "run"}],
  "executor": "http", "executor_config": {"method": "GET", "url": "https://example.com"}
}'
```

## What it doesn't protect

* **The internal ports,** unless you [protect them](#protect-the-connections-between-nodes).
* **Traffic.** Dkron serves plain HTTP. Put a TLS proxy in front of it, or passwords and tokens travel unencrypted.
* **`/health` and `/metrics`.** They stay open for health checks and Prometheus. `/metrics` includes job names, and only exists with `enable-prometheus`.

## Protect the connections between nodes

Nodes talk to each other on ports `8946` (Serf) and `6868` (gRPC and Raft). By default anyone who can reach them can join the cluster, and change jobs and users. Set these options on **every node**:

```yaml
encrypt: a-key-from-dkron-keygen
tls-ca-file: /etc/dkron/tls/ca.crt
tls-cert-file: /etc/dkron/tls/node.crt
tls-key-file: /etc/dkron/tls/node.key
```

* `encrypt` is a key shared by all the nodes. It encrypts port `8946`, and nodes without it can't join.
* The certificates protect port `6868` with mutual TLS: both sides need a certificate signed by the CA and valid for the DNS name `dkron`.

`scripts/setup-node-security.sh` creates everything for the Docker Compose file. For more nodes, run it with their names. Run it again to renew the certificates, which last 825 days. Nodes warn in their log when there are less than 30 days left.

Nodes with and without TLS can't talk to each other, so change all of them at once. The commands `dkron raft` and `dkron leave` need the same `--tls-*` options, or the `DKRON_TLS_*` environment variables.

All certificates have the same permissions. Anyone who takes over a node can control the cluster with its certificate.
