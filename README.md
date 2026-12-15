# azplint

Expand and lint Azure Pipelines YAML locally, without pushing a commit to see what the pipeline turns into.

> Early development: nothing to install or use yet.

## Planned

- `azplint expand [file]`: print the pipeline with its templates and `${{ }}` expressions expanded. It works so far for pipelines of steps, jobs, stages and deployments, with parameters, variables, `if`, `each`, `insert`, templates (also from other repositories, with `--repo alias=dir`), `extends`, triggers, schedules and resources; for anything else it says what is missing. What only the organization knows is checked with `--org https://dev.azure.com/name --project name` and a personal access token in `AZURE_DEVOPS_TOKEN` with the scopes Project and Team (read), Code (read), Build (read), Service Connections (read), Environment (read), Agent Pools (read) and Variable Groups (read): its tasks, with those of its extensions, and the repositories, pipelines, service connections, pools, environments and variable groups of the project. With it, the variables of the organization (`System.CollectionId`, `System.CollectionUri`, …) and of the pipeline's repository (`Build.Repository.Name`, …, if git's remote `origin` is in the project) and of the pipeline whose file it is (`System.DefinitionId`, `Build.DefinitionName`, …, if one pipeline of the project has it) are known, and templates of other repositories that `--repo` doesn't give are fetched with git at the commit their ref names and kept in the user's cache: Azure Repos with the token, GitHub with your own git access or `GITHUB_TOKEN`. Without it, a task azplint doesn't know is a warning and the rest isn't looked up. Builds, packages and webhooks, which the server checks with their services, are not supported.
- `azplint lint`: report mistakes with their file and line.

## License

[MIT](LICENSE)

azplint is an independent project, not affiliated with or endorsed by Microsoft.
