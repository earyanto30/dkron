---
title: Credentials
---

Credentials keep passwords, tokens and keys out of the jobs. Save the secret once in the **Credentials** page of the web UI, and use it in jobs by its name. Nobody can see the secret after saving it, but it can be replaced.

There are three types:

- **Secret text**: a token, a private key or any other text.
- **Username and password**.
- **Env file**: the variables of a `.env` file. Upload the file or paste its content.

Dkron encrypts the secrets with a key derived from the shared key of the cluster, so all the servers need the same [`encrypt`](/docs/basics/configuration) option. If the shared key changes, enter the secrets again.

## Use them in a job

In the executor configuration, the key button inserts a reference to a credential:

| Reference | Value |
|---|---|
| `{{credential:db}}` | The secret or password |
| `{{credential:db:username}}` | The username |

```json
{
  "executor": "http",
  "executor_config": {
    "method": "GET",
    "url": "https://example.com/report",
    "headers": "[\"Authorization: Bearer {{credential:api-token}}\"]"
  }
}
```

The server replaces them each time the job runs. Special characters are escaped in `url`, `index_url` and `headers`, unless the reference is the whole value.

The `command` of the shell, docker and kubernetes executors can't have credentials, nor the `script` and `requirements` of [python](/docs/usage/executors/python). Use environment variables, which also work with any character:

```json
{
  "executor": "shell",
  "executor_config": {
    "shell": "true",
    "command": "mysqldump -h db.example.com -u \"$DB_USER\" app > /backup/app.sql",
    "env": "DB_USER={{credential:db:username}},MYSQL_PWD={{credential:db}}"
  }
}
```

### Use an env file

Set `env_file` to a credential of type **Env file**. It works in the python, shell, docker and kubernetes executors:

```json
{
  "executor": "python",
  "executor_config": {
    "script": "import os\nprint(os.environ['DB_HOST'])",
    "env_file": "{{credential:app-env}}",
    "env": "LOG_LEVEL=debug"
  }
}
```

The job gets each variable of the file. If `env` has the same variable, the one in `env` is used. The file has one `NAME=value` per line:

```bash
# Comments and empty lines are ignored
DB_HOST=db.example.com
DB_PASSWORD='p@ss #word'
export API_KEY=abc$123   # $ has no special meaning
PRIVATE_KEY="-----BEGIN KEY-----
...
-----END KEY-----"
```

Values with ` #`, or with more than one line, need quotes. In double quotes, `\n`, `\"` and `\\` are a new line, a quote and a backslash.

If a credential can't be read when the job runs, the execution fails and its output has the reason. It isn't retried.

## Who can use them

- Without a team, only admins can see and use the credential.
- With a team, the members who can manage its jobs can also use, change and delete it.

To save a job, a user must be able to use all its credentials. Changes to credentials are in the audit log. A credential can't be deleted while a job uses it.

## Limits

- Dkron replaces the secrets with `****` in the output of the job, also when they are encoded as a URL, JSON or base64. **A job can still show them in other ways**, such as one letter per line, or send them somewhere else. Only let people you trust manage jobs.
- Values of a `.env` file with less than 6 characters aren't replaced, such as `true` or `5432`, because the output would be hard to read.
- Jobs with credentials don't show their output until they finish.
- The nodes receive the secrets to run the job. Use [TLS between the nodes](/docs/usage/authentication), or they travel without encryption.
- The kubernetes executor writes the environment variables in the Job it creates, where people with access to the namespace can read them.
- Processors can't use credentials.
