# Manual pipelines

Users with push access can start a manual pipeline from a repository's pipeline page. Choose the source that Woodpecker should use:

- **Branch** runs the current head commit of the selected branch.
- **Tag** runs the commit referenced by the selected tag.
- **Commit** runs a full or short commit SHA.

Additional pipeline variables can be supplied when triggering the run.

## Workflow event

Manual pipeline runs always use the `manual` event, including when their source is a tag. Select workflows with `when.event: manual`; choosing a tag does not select workflows that only use `when.event: tag`.

Pipelines started from a tag or a commit have no branch. `CI_COMMIT_BRANCH` is empty and a condition like `branch: main` does not match, so do not limit the `manual` event to a branch:

```yaml
when:
  - event: manual
  - event: push
    branch: main
```

The workflow files are read from the selected commit. A tag that was created before a workflow supported the `manual` event does not run that workflow.

:::warning
Manual pipelines do not require an approval. Some forges, like GitHub, also find commits of forks by their SHA. Only run commits you trust.
:::
