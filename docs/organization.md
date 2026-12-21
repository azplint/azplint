# The organization: `--org`

```sh
export AZURE_DEVOPS_TOKEN=...   # a personal access token
azplint expand --org https://dev.azure.com/name --project name
```

With it, azplint knows what only the organization knows: its tasks, with those of its extensions; the repositories, pipelines, service connections, pools, environments and variable groups of the project; its variables (`System.CollectionId`, `System.TeamProject`, …), and those of the pipeline's repository and definition when git's remote `origin` is in the project. Templates of other repositories that `--repo` doesn't give are fetched with git at the commit their ref names: Azure Repos with the token, GitHub with your own git access or `GITHUB_TOKEN`.

The token is read from `AZURE_DEVOPS_TOKEN` only, never from a flag, and goes to the organization's host only, over https; git gets it in its environment, never on its command line or on disk. It needs the scope Agent Pools (Read), for the tasks and the pools. These, all read, check more: Project and Team, Code (also to fetch templates), Build, Service Connections, Environment, Variable Groups; without one, a warning says what isn't checked.

Without `--org`, a task azplint doesn't know is a warning, and the rest isn't looked up.

## The cache, and `--no-cache`

Each run with `--org` keeps what it fetched in the user's cache folder (`azplint` in `%LocalAppData%`, `~/Library/Caches` or `~/.cache`):

- A repository's ref is asked for on every run, and its files are fetched once for each commit: a commit's files never change.
- The task list is taken from the cache while it is a day old at most; the tasks change seldom, and the list is large. A task that isn't in it, such as of an extension installed since, makes azplint ask for the list again.
- The rest (pools, environments, service connections, variable groups, pipelines) is asked for on every run.
- When the organization or git can't be asked (no network, a proxy or the service down, no token, a token that isn't valid), what was fetched before is used: a warning says why and when it was fetched, and for a repository which commit. What was never fetched is an error. An organization of the [configuration file](configuration.md), with no token, isn't checked at all, as in a pull request from a fork.

`--no-cache` asks for everything and uses nothing kept, so a failure to ask is an error; what it fetches is kept for the next run. The cache holds the values of the variable groups that aren't secret; secret ones the server never gives.
