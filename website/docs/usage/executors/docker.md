# Docker Executor

The Docker executor runs a container on the target node, using the `docker` command of that node. The container is removed when it finishes.

## Configuration Parameters

| Parameter | Required | Description |
|-----------|:--------:|-------------|
| `image` | Yes | Image to run. It is pulled if the node doesn't have it |
| `command` | No | Command to run in the container. Default: the command of the image |
| `env` | No | Environment variables in the format "KEY1=value1,KEY2=value2" |
| `env_file` | No | A [credential of type Env file](/docs/usage/credentials#use-an-env-file) with more environment variables, like "{{credential:app-env}}" |
| `volumes` | No | Comma separated list of volume mappings, like "/logs:/var/log,data:/data:ro" |
| `timeout` | No | Maximum execution time, like "10m", including the image pull. After it the container is removed and the execution fails. Default: no limit |

Values in `env` and `volumes` can't contain commas.

## Example

```json
{
  "name": "docker-hello",
  "schedule": "@every 1h",
  "tags": {"docker": "true:1"},
  "executor": "docker",
  "executor_config": {
    "image": "alpine:3",
    "command": "sh -c \"echo Hello from $NAME | tee /var/log/hello.log\"",
    "env": "NAME=dkron",
    "volumes": "/logs:/var/log",
    "timeout": "10m"
  }
}
```

The execution succeeds if the container exits with code 0. The command doesn't run in a shell: to use pipes, variables or `&&`, wrap it in `sh -c "..."` as above. The container also gets the job name in `ENV_JOB_NAME`, and the label `io.dkron.job`.

## Node Setup

The target node needs the `docker` command and permission to use the Docker daemon. Use [tags](/docs/usage/target-nodes-spec) to send these jobs only to nodes that have it.

If Dkron itself runs in a container, mount the Docker socket of the host. The Dkron images already include the `docker` command:

```yaml
services:
  dkron-agent:
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
```

Containers then run on the host, next to the Dkron container, so paths in `volumes` are paths of the host.

:::caution
Access to the Docker daemon is equivalent to root access to the host. Anyone who can create jobs that run on that node can take full control of it.
:::

## Limitations

* If the Dkron agent stops while a job is running, its container keeps running until it finishes, and its result is lost. Find these containers with `docker ps --filter label=io.dkron.job`.
* To use a private registry, run `docker login` on the node as the user that runs Dkron.
