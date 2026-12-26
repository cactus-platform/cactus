---
status: accepted
---

# Every attempt to deploy is recorded, and a rollback moves the alias

A failed build left "The build failed" behind, and nobody could tell which commit served an
environment. The table `changes` cannot tell: it keeps one row per content, so a second commit with the
same files is not in it, and an upload has no commit at all. Each attempt is now a row of
`deployments`, with where it came from, who began it, how it ended, and the end of a failed build's
output.

A rollback points the environment at the release of an earlier deployment. Nothing is built, so it
takes seconds and gives exactly what ran before. The settings of `cactus.yaml` and the names of the
variables come back too; the values of secrets do not, because an old secret may have been revoked. It
is recorded like any other deployment, and can be rolled back.

Releases from before this change are not listed, and cannot be rolled back to: nothing says which
environment they served. The commit of an upload is what the client says, and is only shown.
