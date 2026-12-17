# Contributing

Issues and pull requests are welcome.

## Reporting a difference from Azure Pipelines

azplint gives what the server gives, so the server decides what is right. In an [issue](https://github.com/azplint/azplint/issues), include:

- the smallest pipeline (and templates) that shows the difference, without secrets;
- what Azure Pipelines printed: the error, or the expanded YAML (**Download full YAML** in the pipeline editor);
- what azplint printed, and `azplint version`.

A security problem goes the way [SECURITY.md](SECURITY.md) says, not in an issue.

## Building and testing

You need Go (the version in [go.mod](go.mod)) and git.

```sh
go build .
go test ./...
```

Before a pull request, these must pass, as CI runs them:

```sh
gofmt -l .           # prints nothing
go vet ./...
golangci-lint run    # the version in .github/workflows/test.yml
```

## What a change needs

- **A test with every change of behaviour.** Each case in [cases/](cases/) is a pipeline (`azure-pipelines.yml`) with what the server gave for it: `expected.yml` or `expected.error`. The tests compare azplint against all of them.
- **What the server really does.** A case's expected output comes from a run on Azure DevOps, not from reading documentation or guessing. If you can't run it, open an issue with the pipeline instead, and a maintainer will.
- **Go's usual style**: `gofmt`, and no findings of `go vet` or golangci-lint.
- **One change a pull request**, with a commit message of one line that says what it does.

By contributing, you agree that your contribution is under the [MIT license](LICENSE).
