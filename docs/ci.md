# In CI

## Azure Pipelines

An Azure Pipelines step that fails the build when the pipeline wouldn't expand:

```yaml
- script: go run github.com/azplint/azplint@v0.9.0 expand azure-pipelines.yml
  displayName: Check the pipeline
```

`go run` fetches that version, builds it and runs it, on Linux and Windows agents alike. Go is on Microsoft-hosted agents; when theirs is older than azplint needs, `go` fetches a newer one first, so the step takes a minute or two. Any failure fails the step, 3 too: a pipeline azplint can't expand yet stops the build until azplint can. `go run` itself exits with 1 whatever azplint returned; azplint's own code is in the log as `exit status N`.

Pin the version, as above, so a new release doesn't change a build by itself.

To lint, with the findings shown in the run's summary at their files and lines:

```yaml
- script: go run github.com/azplint/azplint@v0.9.0 lint --format azure azure-pipelines.yml
  displayName: Lint the pipeline
```

The step fails on azplint's exit code, not on the issues it prints: an error issue alone leaves the step green. With `continueOnError: true` it ends as "succeeded with issues".

## A container job

A container job runs azplint from its image, with no Go to fetch:

```yaml
- job: lint
  pool:
    vmImage: ubuntu-latest
  container: ghcr.io/azplint/azplint:0.9.0
  steps:
    - script: azplint lint --format azure azure-pipelines.yml
```

The image is tagged with each version and `latest`, for Linux on amd64 and arm64. It is Debian with git, since a container job needs bash and glibc.

## GitHub Actions

In GitHub Actions, the [azplint action](https://github.com/azplint/action) installs a release, checks its attestation and runs it. The findings are annotations on the pull request:

```yaml
- uses: azplint/action@v1
  with:
    args: lint --format github azure-pipelines.yml
```

Its README shows code scanning alerts, which stay open until fixed, the organization's checks and a pinned version.

Code scanning is free in public repositories; a private one needs GitHub Advanced Security. A suppressed finding is left out of the SARIF, because code scanning opens an alert for it whatever the suppression says. The server's errors are alerts too; when azplint fails or can't expand the pipeline yet, the file is empty, and the lint step's log says why.
