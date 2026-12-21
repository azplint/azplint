# Configuration: `.azplint.yml`

The flags a repository always needs can be kept in `.azplint.yml` in its folder:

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

`pipelines` lists a repository's pipelines, so that `azplint lint` with no file lints them all, in one run, with one output. A pipeline's `parameters` and `variables` hold for it alone, under the flags. A file listed twice, as with other parameters, needs a `name` each time; output names the pipeline by it (`deploy/release.yml [prod]:` on standard error, `[prod] job 'deploy'` in a finding). A file given on the command line that is in the list has its settings too: `lint` lints each entry of it, `expand` the first, with a warning if there are more. `--pipeline dev` names an entry in place of a file: `azplint expand --pipeline dev`, or `azplint lint --pipeline prod,dev`. `--param` goes with one pipeline only, since a pipeline that doesn't declare the parameter would fail. Templates don't go in the list: they aren't pipelines, and expand only from one.
