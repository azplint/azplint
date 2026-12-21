# Lint

`azplint lint` expands the pipeline as `expand` does, then looks at the result. It takes several files too, `azplint lint ci.yml deploy.yml`, or lints the `pipelines` of the [configuration](configuration.md): the files must be of one repository; the findings of all are printed together, a line on standard error names its file, and `--org` asks the organization once.

```console
$ azplint lint
azure-pipelines.yml:10:7: warning: unknown-input: job 'build', step 1 (DotNetCoreCLI@2): DotNetCoreCLI@2 has no input 'publishTestResult'; did you mean 'publishTestResults'? The agent never passes it to the task. (DotNetCoreCLI@2, from the tasks built into azplint; if the task has changed since, lint with --org.)
azure-pipelines.yml:13:16: warning: condition-status: job 'build', step 'publish' (CmdLine@2): Condition 'eq(variables['Build.SourceBranch'], 'refs/heads/main')' calls no status function, so it replaces the default succeeded(): the step runs even when an earlier step failed or the job was canceled. Write and(succeeded(), …) unless that is meant.
azure-pipelines.yml:17:14: error: unknown-dependency: job 'deploy': dependencies.build.outputs['publsh.version']: job 'build' has no step named 'publsh'. It is always empty when the pipeline runs.
$ echo $?
1
```

A finding is at the line and column where the YAML is written, also in a template or in jobs and steps passed to one, as a path from the working directory. A pipeline the server would reject gives its errors, as `expand` does, and no other findings.

## Rules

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
| `deprecated-task` | a version of a task its maker marks deprecated, such as `CmdLine@1`, with the newest version that isn't; past its retired date a run marks the job with an error, though the task still runs | warning |
| `run-number` | a run number (`name:`) with `"/:<>\|?@*` outside its macros, a `.` at the end, or too long: the run is numbered by the date instead; at exactly 255 characters it isn't queued at all | warning; error at 255 |
| `dotted-variable` | `variables.Build.SourceBranch`, property syntax through a dot in a variable's name, which is always empty; `variables['Build.SourceBranch']` works | error |
| `env-macro` | a macro in the name of a step's `env`: the step gets no such variable | error |
| `pr-azure-repos` | `pr:` in a pipeline whose git remote is on Azure Repos, where it starts no run: a branch policy does | warning |
| `status-property` | `succeeded().x` or `always()[0]`, an access after a status function in a condition: it is always null when the pipeline runs, so the job or step is skipped, `always` too | error |
| `ignore-comment` | an `azplint-ignore` comment naming something that isn't a rule | warning |

Without `--org`, task inputs are checked against the tasks built into azplint, which may be older than the organization's, so they are warnings.

## Suppressing a finding

To suppress a finding, name its rule in a comment, at the end of its line or alone on the line before; text after ` -- ` is the reason:

```yaml
condition: eq(variables.deploy, 'true')  # azplint-ignore: condition-status
# azplint-ignore: env-shadowed -- set on purpose
env: {BUILD_SOURCEBRANCH: refs/heads/main}
```

A finding in a template is suppressed in the template. `--disable condition-status,deprecated` turns rules off for the whole run.

## Output formats

`--format` chooses the output:

| Format | For |
|---|---|
| `text` | people, and editors that read `file:line:col` (the default) |
| `github` | a GitHub Actions step: each finding is an annotation on its line of the pull request |
| `azure` | an Azure Pipelines step: each finding is an issue of the run, with its file and line |
| `json` | scripts; suppressed findings are listed too; `pipeline` is the configuration's name of the pipeline, if it has one |
| `sarif` | GitHub code scanning and other SARIF viewers; suppressed findings are left out; a result's `properties.pipeline` as in json |

`text`, `github` and `azure` print a finding that a template repeats at one place once.

The server's errors, for which it would reject the pipeline, go to standard error in every format. The formats other than `text` give them as findings too, of the rule `invalid-pipeline`, at their lines, so they show in the pull request, the run or code scanning. When azplint fails or can't expand the pipeline yet (exit codes 2 and 3), nothing is printed on standard output.
