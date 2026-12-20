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
- **Cache.** What `--org` fetched is kept: when the organization can't be asked, it is used, with a warning (from v0.3.0).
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
| Docker | `docker run --rm -v "$PWD:/src" -w /src ghcr.io/azplint/azplint azplint lint`: the image has no entrypoint, so the command starts with `azplint` (from v0.3.0) |

To uninstall, use the same package manager, or delete the binary. With `--org`, azplint also keeps a cache: delete the `azplint` folder in `%LocalAppData%`, `~/Library/Caches` or `~/.cache`.

A release is built by GitHub Actions from its tag, and can't be changed once published. To check that an archive came from it:

```sh
gh attestation verify azplint_0.1.0_linux_amd64.tar.gz -R azplint/azplint
```

An image is attested the same way (from v0.3.0): `gh attestation verify oci://ghcr.io/azplint/azplint:0.3.0 -R azplint/azplint`.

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

The token is read from `AZURE_DEVOPS_TOKEN` only, never from a flag, and goes to the organization's host only, over https; git gets it in its environment, never on its command line or on disk. It needs the scope Agent Pools (Read), for the tasks and the pools. These, all read, check more: Project and Team, Code (also to fetch templates), Build, Service Connections, Environment, Variable Groups; without one, a warning says what isn't checked (from v0.3.0).

Without `--org`, a task azplint doesn't know is a warning, and the rest isn't looked up.

### The cache, and `--no-cache`

Each run with `--org` keeps what it fetched in the user's cache folder (`azplint` in `%LocalAppData%`, `~/Library/Caches` or `~/.cache`), from v0.3.0:

- A repository's ref is asked for on every run, and its files are fetched once for each commit: a commit's files never change.
- The task list is taken from the cache while it is a day old at most; the tasks change seldom, and the list is large. A task that isn't in it, such as of an extension installed since, makes azplint ask for the list again.
- The rest (pools, environments, service connections, variable groups, pipelines) is asked for on every run.
- When the organization or git can't be asked (no network, a proxy or the service down, no token, a token that isn't valid), what was fetched before is used: a warning says why and when it was fetched, and for a repository which commit. What was never fetched is an error. An organization of the configuration file, with no token, isn't checked at all, as in a pull request from a fork.

`--no-cache` asks for everything and uses nothing kept, so a failure to ask is an error; what it fetches is kept for the next run. The cache holds the values of the variable groups that aren't secret; secret ones the server never gives.

### Configuration: `.azplint.yml`

The flags a repository always needs can be kept in `.azplint.yml` in its folder (from v0.3.0):

```yaml
org: https://dev.azure.com/name   # --org
project: name                     # --project
variables:                        # --var
  Build.Reason: PullRequest
repositories:                     # --repo; a folder from this file's
  templates: ../pipeline-templates
tasks: [SonarQubePrepare@5]       # tasks of extensions, known without --org
lint:
  disable: [condition-status]     # --disable
pipelines:                        # what azplint lint lints with no file given
  - azure-pipelines.yml           # a file from this file's folder
  - file: deploy/release.yml
    name: prod                    # needed when a file is listed twice
    parameters:                   # --param
      environment: prod
      regions: [westeurope, eastus]   # a value of any type
    variables: {Build.Reason: Manual} # --var, over the variables above
  - file: deploy/release.yml
    name: dev
    parameters: {environment: dev}
```

A flag wins over the file: `--var` and `--repo` over their name only, and `--disable` adds to `lint.disable`. `--config` reads another file. A key the file doesn't know is an error. There is no key for the token: the file is in the repository, so the token stays in `AZURE_DEVOPS_TOKEN`. Since a pull request can change the file, its `org` must be on `dev.azure.com` or `visualstudio.com`, where the token may go; another one, such as an Azure DevOps Server, is given with `--org`. When the token isn't set, as for a pull request from a fork, the file's organization isn't checked, with a warning, and the rest of the file still counts. Without `--org`, a step of a task in `tasks` expands with no warning; its inputs aren't checked, as azplint doesn't know them.

`pipelines` lists a repository's pipelines, so that `azplint lint` with no file lints them all, in one run, with one output (from v0.3.0). A pipeline's `parameters` and `variables` hold for it alone, under the flags. A file listed twice, as with other parameters, needs a `name` each time; output names the pipeline by it (`deploy/release.yml [prod]:` on standard error, `[prod] job 'deploy'` in a finding). A file given on the command line that is in the list has its settings too: `lint` lints each entry of it, `expand` the first, with a warning if there are more. `--pipeline dev` names an entry in place of a file: `azplint expand --pipeline dev`, or `azplint lint --pipeline prod,dev`. `--param` goes with one pipeline only, since a pipeline that doesn't declare the parameter would fail. Templates don't go in the list: they aren't pipelines, and expand only from one.

## Lint

`azplint lint` expands the pipeline as `expand` does, then looks at the result. It takes several files too, `azplint lint ci.yml deploy.yml`, or lints the `pipelines` of the configuration (from v0.3.0): the files must be of one repository; the findings of all are printed together, a line on standard error names its file, and `--org` asks the organization once.

```console
$ azplint lint
azure-pipelines.yml:10:7: warning: unknown-input: job 'build', step 1 (DotNetCoreCLI@2): DotNetCoreCLI@2 has no input 'publishTestResult'; did you mean 'publishTestResults'? The agent never passes it to the task. (DotNetCoreCLI@2, from the tasks built into azplint; if the task has changed since, lint with --org.)
azure-pipelines.yml:13:16: warning: condition-status: job 'build', step 'publish' (CmdLine@2): Condition 'eq(variables['Build.SourceBranch'], 'refs/heads/main')' calls no status function, so it replaces the default succeeded(): the step runs even when an earlier step failed or the job was canceled. Write and(succeeded(), …) unless that is meant.
azure-pipelines.yml:17:14: error: unknown-dependency: job 'deploy': dependencies.build.outputs['publsh.version']: job 'build' has no step named 'publsh'. It is always empty when the pipeline runs.
$ echo $?
1
```

A finding is at the line and column where the YAML is written, also in a template or in jobs and steps passed to one, as a path from the working directory. A pipeline the server would reject gives its errors, as `expand` does, and no other findings.

| Rule | Finds | Level |
|---|---|---|
| `unknown-input` | a task input the task doesn't declare: the agent never passes it | warning; error with `--org` |
| `input-type` | a boolean or integer input whose value isn't one | warning; error with `--org` |
| `unknown-option` | a pick list input whose value isn't one of its options | warning; error with `--org` |
| `unknown-dependency` | a reference to another job's or stage's output that is always empty at run time | error; warning in a template |
| `env-shadowed` | a step's `env` naming a variable the agent sets itself, which wins | error |
| `readonly-variable` | a script that sets a read-only variable with `task.setvariable`, which fails the step | error |
| `condition-status` | a condition without `succeeded()`, `failed()` or `always()`: it runs after a failure too | warning |
| `deprecated` | an old form the server still takes: `phases`, `queue`, `upload`, … | warning |
| `deprecated-task` | a version of a task its maker marks deprecated, such as `CmdLine@1`, with the newest version that isn't; past its retired date a run marks the job with an error, though the task still runs (from v0.3.0) | warning |
| `run-number` | a run number (`name:`) with `"/:<>\|?@*` outside its macros, a `.` at the end, or too long: the run is numbered by the date instead; at exactly 255 characters it isn't queued at all (from v0.3.0) | warning; error at 255 |
| `dotted-variable` | `variables.Build.SourceBranch`, property syntax through a dot in a variable's name, which is always empty; `variables['Build.SourceBranch']` works (from v0.3.0) | error |
| `env-macro` | a macro in the name of a step's `env`: the step gets no such variable (from v0.3.0) | error |
| `pr-azure-repos` | `pr:` in a pipeline whose git remote is on Azure Repos, where it starts no run: a branch policy does (from v0.3.0) | warning |
| `status-property` | `succeeded().x` or `always()[0]`, an access after a status function in a condition: it is always null when the pipeline runs, so the job or step is skipped, `always` too (from v0.3.0) | error |
| `ignore-comment` | an `azplint-ignore` comment naming something that isn't a rule | warning |

Without `--org`, task inputs are checked against the tasks built into azplint, which may be older than the organization's, so they are warnings.

To suppress a finding, name its rule in a comment, at the end of its line or alone on the line before; text after ` -- ` is the reason:

```yaml
condition: eq(variables.deploy, 'true')  # azplint-ignore: condition-status
# azplint-ignore: env-shadowed -- set on purpose
env: {BUILD_SOURCEBRANCH: refs/heads/main}
```

A finding in a template is suppressed in the template. `--disable condition-status,deprecated` turns rules off for the whole run.

`--format` chooses the output:

| Format | For |
|---|---|
| `text` | people, and editors that read `file:line:col` (the default) |
| `github` | a GitHub Actions step: each finding is an annotation on its line of the pull request |
| `azure` | an Azure Pipelines step: each finding is an issue of the run, with its file and line |
| `json` | scripts; suppressed findings are listed too; `pipeline` is the configuration's name of the pipeline, if it has one |
| `sarif` | GitHub code scanning and other SARIF viewers; suppressed findings are left out; a result's `properties.pipeline` as in json |

`text`, `github` and `azure` print a finding that a template repeats at one place once.

The server's errors, for which it would reject the pipeline, go to standard error in every format. The formats other than `text` give them as findings too, of the rule `invalid-pipeline`, at their lines, so they show in the pull request, the run or code scanning (from v0.3.0). When azplint fails or can't expand the pipeline yet (exit codes 2 and 3), nothing is printed on standard output.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The pipeline expands. `lint`: and no finding is an error; warnings alone give 0. |
| 1 | The pipeline has an error: the server would reject it. `lint`: or a finding is an error. |
| 2 | azplint couldn't run: a wrong flag, a file that can't be read, a token the organization refuses, git failing. |
| 3 | azplint can't expand this pipeline yet; the message says what is missing. |

`lint` of several pipelines gives the worst code of them: 2, then 1, then 3.

## In CI

An Azure Pipelines step that fails the build when the pipeline wouldn't expand:

```yaml
- script: go run github.com/azplint/azplint@v0.2.0 expand azure-pipelines.yml
  displayName: Check the pipeline
```

`go run` fetches that version, builds it and runs it, on Linux and Windows agents alike. Go is on Microsoft-hosted agents; when theirs is older than azplint needs, `go` fetches a newer one first, so the step takes a minute or two. Any failure fails the step, 3 too: a pipeline azplint can't expand yet stops the build until azplint can. `go run` itself exits with 1 whatever azplint returned; azplint's own code is in the log as `exit status N`.

Pin the version, as above, so a new release doesn't change a build by itself.

To lint, with the findings shown in the run's summary at their files and lines:

```yaml
- script: go run github.com/azplint/azplint@v0.2.0 lint --format azure azure-pipelines.yml
  displayName: Lint the pipeline
```

The step fails on azplint's exit code, not on the issues it prints: an error issue alone leaves the step green. With `continueOnError: true` it ends as "succeeded with issues".

A container job runs azplint from its image, with no Go to fetch (from v0.3.0):

```yaml
- job: lint
  pool:
    vmImage: ubuntu-latest
  container: ghcr.io/azplint/azplint:0.3.0
  steps:
    - script: azplint lint --format azure azure-pipelines.yml
```

The image is tagged with each version and `latest`, for Linux on amd64 and arm64. It is Debian with git, since a container job needs bash and glibc.

In GitHub Actions, the [azplint action](https://github.com/azplint/action) installs a release, checks its attestation and runs it. The findings are annotations on the pull request:

```yaml
- uses: azplint/action@v1
  with:
    args: lint --format github azure-pipelines.yml
```

Its README shows code scanning alerts, which stay open until fixed, the organization's checks and a pinned version.

Code scanning is free in public repositories; a private one needs GitHub Advanced Security. A suppressed finding is left out of the SARIF, because code scanning opens an alert for it whatever the suppression says. The server's errors are alerts too; when azplint fails or can't expand the pipeline yet, the file is empty, and the lint step's log says why.

## How close to the server

Every behaviour azplint has was first seen on the server: about 7,400 pipelines, valid and broken ones, were run on Azure DevOps, and their expansions and error messages are kept in [cases/](cases/). The tests check azplint against all of them. Every week a workflow asks Azure DevOps for its built-in tasks and the YAML schema it serves, and the tests check that azplint takes every key and value of the schema: when Microsoft adds one, the pull request it opens says which.

What it doesn't do:

- **Checks the server makes later**, when a run is queued or a job starts: approvals, whether an agent is free, what a task does with its inputs.
- **Resources of other services**: builds, packages and webhooks.
- **YAML syntax errors** are found, but their text may differ from the server's.
- **What it can't expand yet** ends with exit code 3. If one of your pipelines does, an [issue](https://github.com/azplint/azplint/issues) with the smallest YAML that shows it helps most.

When azplint and the server disagree, the server is right: please open an issue with the YAML and the server's message.

## Contributing, security, license

Issues and pull requests are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). Report a vulnerability as [SECURITY.md](SECURITY.md) says.

[MIT](LICENSE). azplint is an independent project, not affiliated with or endorsed by Microsoft.
