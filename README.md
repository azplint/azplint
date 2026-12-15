# azplint

Expand and lint Azure Pipelines YAML locally, without pushing a commit to see what the pipeline turns into.

> Early development: nothing to install or use yet.

## Planned

- `azplint expand [file]`: print the pipeline with its templates and `${{ }}` expressions expanded. It works so far for pipelines of steps, jobs, stages and deployments, with parameters, variables, `if`, `each`, `insert`, templates from the same repository and `extends`; for anything else it says what is missing. What only the organization knows isn't checked: a task from an extension is a warning, and the environment of a deployment isn't looked up.
- `azplint lint`: report mistakes with their file and line.

## License

[MIT](LICENSE)

azplint is an independent project, not affiliated with or endorsed by Microsoft.
