# Python Executor

The Python executor runs a script on the target node, using the `python3` command of that node. It installs the libraries the script needs, and keeps them for the next runs.

## Configuration Parameters

| Parameter | Required | Description |
|-----------|:--------:|-------------|
| `script` | Yes | Python code to run, up to 256 KB |
| `requirements` | No | Libraries to install, one per line, in the format of [requirements.txt](https://pip.pypa.io/en/stable/reference/requirements-file-format/) |
| `env` | No | Environment variables in the format "KEY1=value1,KEY2=value2" |
| `env_file` | No | A [credential of type Env file](/docs/usage/credentials#use-an-env-file) with more environment variables, like "{{credential:app-env}}" |
| `timeout` | No | Maximum execution time, like "10m", including the installation of the libraries. After it the script and its child processes are stopped, and the execution fails. Default: no limit |
| `cache` | No | "false" installs the libraries again in each run, and deletes them after it. Default: "true" |
| `index_url` | No | Package index to download the libraries from. Default: the one configured in pip, usually PyPI |

## Example

```json
{
  "name": "python-hello",
  "schedule": "@every 1h",
  "executor": "python",
  "executor_config": {
    "script": "import os, requests\nr = requests.get(os.environ['URL'], timeout=10)\nr.raise_for_status()\nprint(r.status_code)",
    "requirements": "requests==2.32.3",
    "env": "URL=https://example.com",
    "timeout": "10m"
  }
}
```

The execution fails if the script ends with an exception or with an exit code other than 0, such as `sys.exit(1)`. The script also gets the job name in `ENV_JOB_NAME`.

The script runs in an empty temporary directory that is deleted when it ends. Write the files you want to keep to another path.

In the web UI, the buttons below `script` and `requirements` upload them from a file and download them. The page of the job also has the download buttons. Anyone who can view the job can read them.

## How the libraries are kept

- Each different list of libraries gets its own [virtual environment](https://docs.python.org/3/library/venv.html), so the libraries of a job don't affect other jobs. Jobs with the same list, `index_url` and version of Python share it.
- They are installed the first time a job needs them. Later runs start immediately, and don't need the package index.
- **A library without a version, like `requests`, stays in the version that was installed first.** Set the version, like `requests==2.32.3`, and change it to update.
- Libraries that weren't used in 30 days are deleted when another job installs new ones.
- They are in `~/.cache/dkron-python` of the user that runs Dkron. It's safe to delete that directory when no job is running.

If Dkron runs in a container, keep that directory in a volume, or the libraries are installed again each time the container is recreated. Don't share the volume between nodes:

```yaml
services:
  dkron-agent:
    volumes:
      - agent-python-cache:/root/.cache/dkron-python
```

## Secrets and private libraries

The script and the requirements can't have [credentials](/docs/usage/credentials). Use `env` for the script, and `index_url` for a private package index:

```json
{
  "script": "import os\npassword = os.environ['DB_PASSWORD']",
  "requirements": "our-library==1.4.0",
  "env": "DB_PASSWORD={{credential:db}}",
  "index_url": "https://{{credential:pypi:username}}:{{credential:pypi}}@pypi.example.com/simple"
}
```

## Node Setup

The Dkron images include Python 3.12. Other nodes need `python3` with its `venv` module (`python3-venv` in Debian and Ubuntu). It isn't available on Windows.

The images are based on Alpine and don't have a compiler, so libraries must have a `musllinux` or a pure Python package. Most of the popular ones do, but not PyTorch or TensorFlow, for example. For these, or for another version of Python, use the [Docker executor](/docs/usage/executors/docker) with an image like `python:3.13`.

:::caution
Scripts and their libraries run with the permissions of Dkron, and can take control of the node. By default only admins can create or edit these jobs. Only install libraries you trust.
:::
