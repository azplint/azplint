# azplint

[![test](https://github.com/azplint/azplint/actions/workflows/test.yml/badge.svg)](https://github.com/azplint/azplint/actions/workflows/test.yml)
[![release](https://img.shields.io/github/v/release/azplint/azplint?sort=semver)](https://github.com/azplint/azplint/releases/latest)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/azplint/azplint/badge)](https://scorecard.dev/viewer/?uri=github.com/azplint/azplint)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/18276/badge)](https://www.bestpractices.dev/projects/18276)
[![license](https://img.shields.io/github/license/azplint/azplint)](LICENSE)

See what your Azure Pipelines YAML expands into, with the same errors Azure DevOps would give, without pushing a commit. Then lint it for mistakes that pass validation but go wrong when the pipeline runs.

> [!NOTE]
> azplint is new: until 1.0, its flags and output may change.

- **The server's result.** Templates, parameters, variables, `${{ if }}`, `${{ each }}`, `extends`, triggers and resources are expanded as Azure Pipelines does, and an error is the server's own message, at the same line and column.
- **Templates from other repositories.** Given as folders with `--repo`, or fetched with git with `--org`.
- **What the organization has.** With `--org`, its tasks, pools, environments, service connections, variable groups and pipelines are checked, as the server does.
- **Cache.** What `--org` fetched is kept: when the organization can't be asked, it is used, with a warning.
- **Lint.** `azplint lint` finds what expands fine and still goes wrong: a task input the agent never passes, an output reference that is always empty, a condition that runs after a failure. For editors, GitHub, Azure Pipelines and code scanning.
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
| Docker | `docker run --rm -v "$PWD:/src" -w /src ghcr.io/azplint/azplint azplint lint`: the image has no entrypoint, so the command starts with `azplint` |

To uninstall, use the same package manager, or delete the binary. With `--org`, azplint also keeps a cache: delete the `azplint` folder in `%LocalAppData%`, `~/Library/Caches` or `~/.cache`.

A release is built by GitHub Actions from its tag, and can't be changed once published. To check that an archive came from it:

```sh
gh attestation verify azplint_0.9.0_linux_amd64.tar.gz -R azplint/azplint
```

An image is attested the same way: `gh attestation verify oci://ghcr.io/azplint/azplint:0.9.0 -R azplint/azplint`.

## Usage

```sh
azplint expand                          # azure-pipelines.yml
azplint expand ci/build.yml -p env=prod # a parameter the run is started with
azplint expand --var Build.Reason=PullRequest
azplint expand -r templates=../templates # templates@templates from a folder
```

The pipeline's repository is the nearest folder above the file with `.git` (else the file's own folder; `--root` gives another): a template path that starts with `/` is read from there, and the file's name in messages is its path from there. Variables of the server that aren't given are those of a run started by hand on the branch `main`. `azplint expand --help` lists all flags.

With `--org`, azplint checks what only the organization knows, such as its tasks, service connections and environments, and fetches templates of other repositories:

```sh
export AZURE_DEVOPS_TOKEN=...   # a personal access token
azplint expand --org https://dev.azure.com/name --project name
```

The token's scopes and the cache are in [docs/organization.md](docs/organization.md). The flags a repository always needs can be kept in `.azplint.yml`: [docs/configuration.md](docs/configuration.md).

## Lint

`azplint lint` expands the pipeline as `expand` does, then looks at the result:

```console
$ azplint lint
azure-pipelines.yml:10:7: warning: unknown-input: job 'build', step 1 (DotNetCoreCLI@2): DotNetCoreCLI@2 has no input 'publishTestResult'; did you mean 'publishTestResults'? The agent never passes it to the task. (DotNetCoreCLI@2, from the tasks built into azplint; if the task has changed since, lint with --org.)
azure-pipelines.yml:13:16: warning: condition-status: job 'build', step 'publish' (CmdLine@2): Condition 'eq(variables['Build.SourceBranch'], 'refs/heads/main')' calls no status function, so it replaces the default succeeded(): the step runs even when an earlier step failed or the job was canceled. Write and(succeeded(), …) unless that is meant.
azure-pipelines.yml:17:14: error: unknown-dependency: job 'deploy': dependencies.build.outputs['publsh.version']: job 'build' has no step named 'publsh'. It is always empty when the pipeline runs.
$ echo $?
1
```

The rules, how to suppress a finding, and the output formats for GitHub, Azure Pipelines, scripts and code scanning are in [docs/lint.md](docs/lint.md).

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The pipeline expands. `lint`: and no finding is an error; warnings alone give 0. |
| 1 | The pipeline has an error: the server would reject it. `lint`: or a finding is an error. |
| 2 | azplint couldn't run: a wrong flag, a file that can't be read, a token the organization refuses, git failing. |
| 3 | azplint can't expand this pipeline yet; the message says what is missing. |

`lint` of several pipelines gives the worst code of them: 2, then 1, then 3. `azplint` with no arguments prints its help and gives 0.

## In CI

An Azure Pipelines step that lints the pipeline, with the findings in the run's summary at their files and lines:

```yaml
- script: go run github.com/azplint/azplint@v0.9.0 lint --format azure azure-pipelines.yml
  displayName: Lint the pipeline
```

In GitHub Actions, the [azplint action](https://github.com/azplint/action):

```yaml
- uses: azplint/action@v1
  with:
    args: lint --format github azure-pipelines.yml
```

A container job, what the exit code means under `go run`, and code scanning are in [docs/ci.md](docs/ci.md).

## How close to the server

Every behaviour azplint has was first seen on the server: about 7,400 pipelines, valid and broken ones, were run on Azure DevOps, and their expansions and error messages are kept in [cases/](cases/). The tests check azplint against all of them. Every week workflows ask Azure DevOps about every case again, and for its built-in tasks and the YAML schema it serves; the tests check that azplint takes every key and value of the schema. When the server changes, the pull request they open shows what.

What it doesn't do:

- **Checks the server makes later**, when a run is queued or a job starts: approvals, whether an agent is free, what a task does with its inputs.
- **Resources of other services**: builds, packages and webhooks.
- **YAML syntax errors** are found, but their text may differ from the server's.
- **What it can't expand yet** ends with exit code 3. If one of your pipelines does, an [issue](https://github.com/azplint/azplint/issues) with the smallest YAML that shows it helps most.

When azplint and the server disagree, the server is right: please open an issue with the YAML and the server's message.

## Documents

- [docs/organization.md](docs/organization.md): `--org`, what it checks, the token and its scopes, the cache and `--no-cache`.
- [docs/configuration.md](docs/configuration.md): `.azplint.yml`, and the pipelines `azplint lint` lints with no file given.
- [docs/lint.md](docs/lint.md): the rules, suppressing a finding, the output formats.
- [docs/ci.md](docs/ci.md): Azure Pipelines, a container job, GitHub Actions and code scanning.

## Contributing, security, license

Issues and pull requests are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). Report a vulnerability as [SECURITY.md](SECURITY.md) says.

[MIT](LICENSE). azplint is an independent project, not affiliated with or endorsed by Microsoft.
