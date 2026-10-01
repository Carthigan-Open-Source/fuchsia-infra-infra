# Multi-Repo Roll Resolver

This tool implements support for rolling multiple repositories together at
specific revisions, handling dependencies between repositories expressed as
`Depends-on` footers in commit messages.

Usage:

```shell
multi-repo-roll-resolver -branch main <repo1>,<oldcommit1>,<newcommit1> <repo2>,<oldcommit2>,<newcommit2>
```

Where each `<oldcommit>` is the currently pinned version of the corresponding
repository and `<newcommit>` is the commit to which each repository should be
rolled.

If `-error-output <file>` is set, the tool also writes a human-readable error
message if any unmerged CL has been blocking already-landed commits from
rolling for more than 30 minutes (typically the unsubmitted half of a pair of
circularly dependent CLs), or an empty file if nothing is overdue.
