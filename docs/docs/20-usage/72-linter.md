# Linter

Woodpecker automatically lints your workflow files for errors, deprecations and bad habits. Errors and warnings are shown in the UI for any pipelines.

![errors and warnings in UI](./linter-warnings-errors.png)

## Running the linter from CLI

You can run the linter also manually from the CLI:

```shell
woodpecker-cli lint <workflow files>
```

If you lint a folder like `.woodpecker/`, it also checks that the `depends_on` of each workflow names an existing workflow and that workflows do not depend on each other in a loop.

## Image references

The linter warns when a clone step, workflow step or service has an invalid container image reference. For example, an indentation mistake can turn `image: alpine` and the next command into a single value, `alpine - echo Hello`. The warning identifies the affected `image` field.

Step images that look like executable paths, such as `/usr/bin/tree` or `./build`, are allowed for the [local backend](../30-administration/10-configuration/11-backends/30-local.md#plugins). Use `woodpecker-cli lint --strict` to treat warnings as errors.

The CLI cannot resolve compile-time variables or matrix values, so references containing substitutions such as `${IMAGE}` or `alpine:${TAG:-latest}` are checked after substitution when the workflow is built.

## Bad habit warnings

Woodpecker warns you if your configuration contains some bad habits.

### Event filter for all steps

All your items in `when` blocks should have an `event` filter, so no step runs on all events. This is recommended because if new events are added, your steps probably shouldn't run on those as well.

Examples of an **incorrect** config for this rule:

```yaml
when:
  - branch: main
  - event: tag
```

This will trigger the warning because the first item (`branch: main`) does not filter with an event.

```yaml
steps:
  - name: test
    when:
      branch: main

  - name: deploy
    when:
      event: tag
```

Examples of a **correct** config for this rule:

```yaml
when:
  - branch: main
    event: push
  - event: tag
```

```yaml
steps:
  - name: test
    when:
      event: [tag, push]

  - name: deploy
    when:
      - event: tag
```
