# Linter

Woodpecker automatically lints your workflow files for errors, deprecations and bad habits. Errors and warnings are shown in the UI for any pipelines.

![errors and warnings in UI](./linter-warnings-errors.png)

## Running the linter from CLI

You can run the linter also manually from the CLI:

```shell
woodpecker-cli lint <workflow files>
```

If you lint a folder like `.woodpecker/`, it also checks that the `depends_on` of each workflow names an existing workflow and that workflows do not depend on each other in a loop.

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

### Matrix variables in labels

Use compile-time substitution, `${PLATFORM}`, when referring to a defined matrix variable in an agent-selection label. A bare `$PLATFORM` is a literal label value and the workflow may remain pending if no agent advertises it.

For example, this triggers a warning:

```yaml
matrix:
  PLATFORM: [linux/amd64, linux/arm64]
labels:
  platform: $PLATFORM
```

Use braces to select an agent for each platform instead:

```yaml
matrix:
  PLATFORM: [linux/amd64, linux/arm64]
labels:
  platform: ${PLATFORM}
```

The warning does not change label values or apply to shell commands.
