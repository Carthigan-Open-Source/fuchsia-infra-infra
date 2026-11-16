# casfs-tree

`casfs-tree` is a command-line wrapper around [`rbetree`](../../rbetree). It
snapshots a directory tree into RBE CAS and materializes it onto `casfs`
(ABFS) mounts as lazy stubs.

Its first user is pre-warming the build output directory (`out/`) of new ABFS
workspaces for Fuchsia developers: a builder pushes a snapshot of a built
`out/`, and `fx set` in a fresh workspace materializes it so the first
`fx build` is incremental instead of clean. It isn't used by `fint` or by CI
build/test builders.

Design: [Pre-warmed out/ for ABFS workspaces with RBETree](https://docs.google.com/document/d/1ZBFOP4qpcCni4NZ9F2deHuZKKitJSYbtPcdjUZ1W24M/edit?resourcekey=0-OEpAE5JrhNyzeqpBGEYqTA).

## Commands

* `casfs-tree push`: walks a directory, uploads files not already in CAS plus
  the RBETree manifest, optionally publishes a pointer to it on the ABFS
  server, and prints the tree digest.
* `casfs-tree materialize`: resolves a tree by pointer key or digest and
  recreates it under a destination directory as `casfs` stubs and symlinks,
  optionally setting one uniform mtime on everything it creates.

Run `casfs-tree help <command>` for flags.

## Distribution

Like the other tools in `cmd/`, `casfs-tree` is built and published to CIPD by
the `infra/infra` tools builder; `fuchsia.git` pins it in
`manifests/prebuilts`.
