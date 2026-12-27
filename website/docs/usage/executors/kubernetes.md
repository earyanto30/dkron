# Kubernetes Executor

The Kubernetes executor runs a container as a Kubernetes Job and waits for it. Dkron shows the output and the result of the container, and then deletes the Kubernetes Job.

## Configuration Parameters

| Parameter | Required | Description |
|-----------|:--------:|-------------|
| `image` | Yes | Image to run |
| `command` | No | Arguments for the entrypoint of the image, as in `docker run`. Default: the command of the image |
| `env` | No | Environment variables in the format "KEY1=value1,KEY2=value2". Values can't contain commas |
| `env_file` | No | A [credential of type Env file](/docs/usage/credentials#use-an-env-file) with more environment variables, like "{{credential:app-env}}" |
| `context` | No | Context of the kubeconfig file. Default: its current context |
| `namespace` | No | Namespace of the Job. Default: the one of the context |
| `cpu` | No | CPU reserved for the container, which is also its limit, like "500m" |
| `memory` | No | Memory reserved for the container, which is also its limit, like "256Mi" |
| `timeout` | No | Maximum execution time, like "10m", including the image pull. After it the Job is deleted and the execution fails. Default: no limit |

Set a `timeout`: without it, a Job that doesn't fit in the cluster waits forever.

## Example

```json
{
  "name": "kubernetes-hello",
  "schedule": "@every 1h",
  "tags": {"kubernetes": "true:1"},
  "executor": "kubernetes",
  "executor_config": {
    "image": "alpine:3",
    "command": "sh -c \"echo Hello from $NAME\"",
    "env": "NAME=dkron",
    "timeout": "10m"
  }
}
```

The execution succeeds if the container exits with code 0. The command doesn't run in a shell: to use pipes, variables or `&&`, wrap it in `sh -c "..."` as above. The container also gets the job name in `ENV_JOB_NAME`.

## Node Setup

The node that runs the job needs access to the cluster. Use [tags](/docs/usage/target-nodes-spec) to send these jobs only to nodes that have it. The executor looks for the cluster in this order:

1. The kubeconfig file in the `KUBECONFIG` environment variable of the Dkron agent.
2. `~/.kube/config` of the user that runs Dkron.
3. The service account of the pod, if Dkron runs in Kubernetes.

`docker-compose.prod.yml` mounts the `kube` folder of the repository in the agent and uses `kube/config`. To create that file with an account that can only manage Jobs and read their output in one namespace, run this as an admin of the cluster:

```bash
scripts/setup-kubernetes.sh
```

It uses the current context of `kubectl`. Set `KUBE_CONTEXT`, `KUBE_NAMESPACE` or `KUBE_SERVER` to change the context, the namespace (`dkron`) or the address of the cluster.

You can also copy your own kubeconfig file there, but then the jobs get all its permissions. It must work inside the container:

* The address of the cluster can't be `127.0.0.1` or `localhost`, because that is the container itself.
* Certificates must be in the file. `kubectl config view --minify --flatten` includes them. Its output has your credentials, so keep it private.
* Login programs like `aws` or `gke-gcloud-auth-plugin` aren't in the Dkron image.

## Permissions

The account needs these permissions in the namespace:

| Resource | Verbs |
|----------|-------|
| `jobs` in the `batch` group | `create`, `get`, `delete` |
| `pods` | `list` |
| `pods/log` | `get` |

:::caution
An account that can create Jobs can use any secret, volume and service account of the namespace. Use a namespace only for Dkron, and enforce a [Pod Security Standard](https://kubernetes.io/docs/concepts/security/pod-security-standards/) in it. `setup-kubernetes.sh` does both.
:::

The containers don't get a token of the Kubernetes API.

## Limitations

* If the Dkron agent stops while a job is running, the container keeps running and its result is lost. The cluster deletes the Job one hour after it finishes. Find them with `kubectl get jobs -l app.kubernetes.io/managed-by=dkron`.
* Volumes, secrets and pod templates aren't supported.
* To use a private registry, add the `imagePullSecrets` to the `default` service account of the namespace.
