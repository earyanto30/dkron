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

The first time the cluster starts without users, the leader creates a user called `admin` with that password. After that the option is ignored: change the password from the **Users** page of the web UI. Passwords must have between 8 and 72 bytes.

There is no password reset, so keep a second admin user in case you lose the password of the first one.

## Roles

| Role | Permissions |
|------|-------------|
| `viewer` | Read jobs, executions, statistics and cluster members |
| `operator` | Everything a viewer can do, plus create, change, run, toggle and delete jobs |
| `admin` | Everything an operator can do, plus manage users and notifications, pause and unpause new jobs, restore backups, make a node leave and read `/debug/vars` |

Users are stored in the cluster, replicated like jobs. The last admin can't be deleted or change role.

:::caution
Operators can run any command on your nodes through the shell executor. Give this role only to people you would trust with access to those machines.
:::

## Use the API

Log in to get a token, and send it in the `Authorization` header. Tokens last 24 hours. Changing the password of a user or deleting it revokes its tokens.

```bash
TOKEN=$(curl -s localhost:8080/v1/login \
  -d '{"username": "admin", "password": "a-long-password"}' | jq -r .token)

curl -H "Authorization: Bearer $TOKEN" localhost:8080/v1/jobs

# Create a user
curl -H "Authorization: Bearer $TOKEN" localhost:8080/v1/users \
  -d '{"username": "alice", "password": "another-password", "role": "operator"}'

# Change the role of a user. Add "password" to change it too
curl -X PUT -H "Authorization: Bearer $TOKEN" localhost:8080/v1/users/alice \
  -d '{"role": "viewer"}'
```

## What it doesn't protect

* **The internal ports.** Nodes talk to each other on ports `6868` (gRPC) and `8946` (Serf) without user authentication. Anyone who can reach port `6868` can change jobs and users, so only expose it to other Dkron nodes.
* **Traffic.** Dkron serves plain HTTP. Put a TLS proxy in front of it, or passwords and tokens travel unencrypted.
* **`/health` and `/metrics`.** They stay open for health checks and Prometheus. `/metrics` includes job names, and only exists with `enable-prometheus`.
