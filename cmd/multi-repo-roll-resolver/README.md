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

If `-dest-repo <remote>,<revision>` (and optional `-dest-branch <branch>`) is
set, `Depends-on` footers targeting the destination repository are also checked
against `<revision>` so commits are held back until their destination-repo
dependencies have landed.

If `-error-output <file>` is set, the tool also writes a human-readable error
message if any unmerged CL has been blocking already-landed commits from
rolling for more than 30 minutes (typically the unsubmitted half of a pair of
circularly dependent CLs), or an empty file if nothing is overdue.

## Reverts

If a commit in the roll range is reverted by a later commit in the same repo
and roll range (detected via the `This reverts commit <sha>.` line that Gerrit
adds to revert commit messages), the reverted commit's `Depends-on` footers are
ignored and it's always rolled in the same batch as its revert. This makes it
possible to unblock the roller by reverting the landed half of a pair of
circularly dependent CLs whose other half can't land. If the revert is itself
reverted (relanded) within the roll range, the original dependencies apply
again.
