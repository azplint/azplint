# azplint

[![test](https://github.com/azplint/azplint/actions/workflows/test.yml/badge.svg)](https://github.com/azplint/azplint/actions/workflows/test.yml)
[![release](https://img.shields.io/github/v/release/azplint/azplint?sort=semver)](https://github.com/azplint/azplint/releases/latest)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/azplint/azplint/badge)](https://scorecard.dev/viewer/?uri=github.com/azplint/azplint)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/18276/badge)](https://www.bestpractices.dev/projects/18276)
[![license](https://img.shields.io/github/license/azplint/azplint)](LICENSE)

Expand Azure Pipelines YAML locally, with the errors the server would give, without pushing a commit to see what the pipeline turns into.

> [!NOTE]
> azplint is new: until 1.0, its flags and output may change. `azplint expand` is done; `azplint lint` is next.

- **The server's result.** Templates, parameters, variables, `${{ if }}`, `${{ each }}`, `extends`, triggers and resources are expanded as Azure Pipelines does, and an error is the server's own message, at the same line and column.
- **Templates from other repositories.** Given as folders with `--repo`, or fetched with git with `--org`.
- **What the organization has.** With `--org`, its tasks, pools, environments, service connections, variable groups and pipelines are checked, as the server does.
- **Offline.** With `--offline`, what was fetched before is used, with no network and no token.
- **Honest about gaps.** What azplint can't expand yet ends with exit code 3 and says what is missing; it never guesses.

## Example

`templates/build.yml`:

```yaml
parameters:
- name: configuration
  type: string
  values: [Debug, Release]
- name: projects
  type: object
  default: [app]

steps:
- ${{ each p in parameters.projects }}:
  - script: dotnet build ${{ p }} -c ${{ parameters.configuration }}
```

`azure-pipelines.yml`, with a typo:

```yaml
trigger: [main]

extends:
  template: templates/build.yml
  parameters:
    configuraton: Release
    projects: [api, web]
```

```console
$ azplint expand
/azure-pipelines.yml (Line: 6, Col: 19): Unexpected parameter 'configuraton'
A value for the 'configuration' parameter must be provided.
$ echo $?
1
```

With the typo fixed, the pipeline as the server runs it:

```console
$ azplint expand
trigger:
  branches:
    include:
    - main
stages:
- stage: __default
  jobs:
  - job: Job
    steps:
    - task: CmdLine@2
      inputs:
        script: dotnet build api -c Release
    - task: CmdLine@2
      inputs:
        script: dotnet build web -c Release
```

## Install

| Where | How |
|---|---|
| Windows | `winget install azplint.azplint` |
| Windows | `scoop bucket add azplint https://github.com/azplint/scoop-bucket`<br>`scoop install azplint` |
| macOS, Linux | `brew install --cask azplint/tap/azplint` |
| Debian, Fedora, Alpine | the `.deb`, `.rpm` or `.apk` of a [release](https://github.com/azplint/azplint/releases/latest) |
| Anywhere | the archive of a [release](https://github.com/azplint/azplint/releases/latest): one binary, nothing else |
| With Go | `go install github.com/azplint/azplint@latest`: the binary goes to `$(go env GOPATH)/bin`, which must be in `PATH` |

To uninstall, use the same package manager, or delete the binary. With `--org`, azplint also keeps a cache: delete the `azplint` folder in `%LocalAppData%`, `~/Library/Caches` or `~/.cache`.

A release is built by GitHub Actions from its tag, and can't be changed once published. To check that an archive came from it:

```sh
gh attestation verify azplint_0.1.0_linux_amd64.tar.gz -R azplint/azplint
```

## Usage

```sh
azplint expand                          # azure-pipelines.yml
azplint expand ci/build.yml -p env=prod # a parameter the run is started with
azplint expand --var Build.Reason=PullRequest
azplint expand -r templates=../templates # templates@templates from a folder
```

The pipeline's repository is the nearest folder above the file with `.git` (else the file's own folder; `--root` gives another): a template path that starts with `/` is read from there, and the file's name in messages is its path from there. Variables of the server that aren't given are those of a run started by hand on the branch `main`. `azplint expand --help` lists all flags.

### The organization: `--org`

```sh
export AZURE_DEVOPS_TOKEN=...   # a personal access token
azplint expand --org https://dev.azure.com/name --project name
```

With it, azplint knows what only the organization knows: its tasks, with those of its extensions; the repositories, pipelines, service connections, pools, environments and variable groups of the project; its variables (`System.CollectionId`, `System.TeamProject`, …), and those of the pipeline's repository and definition when git's remote `origin` is in the project. Templates of other repositories that `--repo` doesn't give are fetched with git at the commit their ref names: Azure Repos with the token, GitHub with your own git access or `GITHUB_TOKEN`.

The token is read from `AZURE_DEVOPS_TOKEN` only, never from a flag, and goes to the organization's host only, over https; git gets it in its environment, never on its command line or on disk. It needs these scopes, all read: Project and Team, Code, Build, Service Connections, Environment, Agent Pools, Variable Groups.

Without `--org`, a task azplint doesn't know is a warning, and the rest isn't looked up.

### Offline: `--offline`

```sh
azplint expand --org https://dev.azure.com/name --project name --offline
```

Each run with `--org` keeps what it fetched in the user's cache folder (`azplint` in `%LocalAppData%`, `~/Library/Caches` or `~/.cache`). `--offline` uses it and asks nothing: no network, no token. A repository is read at the commit its ref named when it was last fetched, and a warning says which commit and when. What was never fetched is an error that says so. The cache holds the values of the variable groups that aren't secret; secret ones the server never gives.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The pipeline expands. |
| 1 | The pipeline has an error: the server would reject it. |
| 2 | azplint couldn't run: a wrong flag, a file that can't be read, a token the organization refuses, git failing. |
| 3 | azplint can't expand this pipeline yet; the message says what is missing. |

## In CI

An Azure Pipelines step that fails the build when the pipeline wouldn't expand:

```yaml
- script: go run github.com/azplint/azplint@v0.1.0 expand azure-pipelines.yml
  displayName: Check the pipeline
```

`go run` fetches that version, builds it and runs it, on Linux and Windows agents alike. Go is on Microsoft-hosted agents; when theirs is older than azplint needs, `go` fetches a newer one first, so the step takes a minute or two. Any failure fails the step, 3 too: a pipeline azplint can't expand yet stops the build until azplint can. `go run` itself exits with 1 whatever azplint returned; azplint's own code is in the log as `exit status N`.

Pin the version, as above, so a new release doesn't change a build by itself.

## How close to the server

Every behaviour azplint has was first seen on the server: about 7,400 pipelines, valid and broken ones, were run on Azure DevOps, and their expansions and error messages are kept in [cases/](cases/). The tests check azplint against all of them.

What it doesn't do:

- **Checks the server makes later**, when a run is queued or a job starts: approvals, whether an agent is free, what a task does with its inputs.
- **Resources of other services**: builds, packages and webhooks.
- **YAML syntax errors** are found, but their text may differ from the server's.
- **What it can't expand yet** ends with exit code 3. If one of your pipelines does, an [issue](https://github.com/azplint/azplint/issues) with the smallest YAML that shows it helps most.

When azplint and the server disagree, the server is right: please open an issue with the YAML and the server's message.

## Contributing, security, license

Issues and pull requests are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). Report a vulnerability as [SECURITY.md](SECURITY.md) says.

[MIT](LICENSE). azplint is an independent project, not affiliated with or endorsed by Microsoft.
