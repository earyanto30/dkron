---
title: Job history
---

Dkron keeps the last executions of each job with their output. By default it keeps 100 of each job, without a time limit.

## Limits of the cluster

Admins change them in the **Job history** page of the web UI, or with the API:

```bash
curl -X PUT localhost:8080/v1/retention -d '{"max_executions": 200, "max_days": 30}'
```

| Setting | Default | Limits |
|---------|---------|--------|
| `max_executions`: executions to keep of each job | 100 | 1 to 1000 |
| `max_days`: days to keep them | 0, without a time limit | 0 to 3650 |

An execution is deleted when it's over any of the two limits.

:::caution
Saving lower limits deletes the older executions immediately, and they can't be recovered.
:::

## Limits of a job

A job can have its own limits, which replace the ones of the cluster:

```json
{
  "name": "backup",
  "schedule": "0 2 * * *",
  "keep_executions": 400,
  "keep_days": 365
}
```

Without one of them, or with 0, the job uses the limit of the cluster.

## How it works

- `max_executions` is applied each time a job runs. A run on several nodes, or with retries, has one execution for each.
- `max_days` is applied every hour by the leader.
- The executions of the last run of a job are always kept, so you can see its last result.
- The number of successes and errors of a job, and the chart of the dashboard for admins, don't change when executions are deleted.
- The history is loaded in memory. The output of an execution can use up to 256 KB, so 1000 executions with a lot of output need up to 256 MB in each server.

To keep the output for longer, send it elsewhere with a [processor](/docs/usage/processors).

## Output of running jobs

Open an execution in the **Executions** tab of the job, or in **Running**, to follow its output while it runs. It updates every second, and shows the last 256 KB. With the API, get the execution again to see its output so far:

```bash
curl localhost:8080/v1/jobs/backup/executions/<execution id>
```

- It works with the `shell`, `docker`, `kubernetes` and `python` executors. The others show their output when they finish.
- [Credentials](credentials.md) are hidden, as in the final output.
- Many programs keep their output for a while when it isn't a terminal, so it arrives in blocks. For example, use `stdbuf -oL` with the shell executor, or `python -u`. The `python` executor does it for you.
