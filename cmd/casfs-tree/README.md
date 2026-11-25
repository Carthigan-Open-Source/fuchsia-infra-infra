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

## Producer

`casfs-tree push -dir <dir>` walks a directory, uploads the files not already in
CAS plus the RBETree blob, and prints the RBETree's CAS digest
(`<sha256>/<size>`). `-exclude` (repeatable) omits paths; `-json-output` writes
a summary for recipes.

## Consumer

`casfs-tree materialize -digest <digest> -dir <dest>` reads the RBETree blob
from CAS and recreates the tree under `<dest>` as `casfs` stubs and symlinks.
Files matching a repeatable `-eager` pattern are downloaded instead, and
`-clamp-mtime` sets one mtime on everything created. On a disk that isn't
`casfs`, `-eager '*'` downloads everything.

Run `casfs-tree help <command>` for flags.

## Example: pre-warming out/

The producer, after a clean build:

```
casfs-tree push -rbe-instance projects/rbe-fuchsia-prod/instances/default \
  -dir out/default -allow-external-symlinks \
  -exclude .ninja_lock -exclude _build_logs -exclude bazel_logs \
  -exclude 'gen/build/bazel/output_base/server' \
  -json-output push.json
```

The consumer, in a casfs workspace:

```
casfs-tree materialize -rbe-instance projects/rbe-fuchsia-prod/instances/default \
  -digest <digest> -dir out/default -allow-external-symlinks \
  -eager '*.ninja' -eager '*.ninja.d' -eager .ninja_deps -eager .ninja_log \
  -clamp-mtime now
```

* `-allow-external-symlinks`: `out/` links into `../../src` and `../../prebuilt`.
* `-eager` the Ninja build-graph files: Ninja reads them single-threaded at
  startup, so leaving them as stubs stalled the first build for 13 minutes on
  a 96-core host.
* `-clamp-mtime`: one mtime newer than the sources, so Ninja treats the
  restored outputs as up to date.
* If the workspace path differs from the producer's, files in `out/` that embed
  the absolute path still point at the producer's tree; the caller has to
  rewrite them.

## Distribution

Like the other tools in `cmd/`, `casfs-tree` is built and published to CIPD by
the `infra/infra` tools builder; `fuchsia.git` pins it in
`manifests/prebuilts`.
