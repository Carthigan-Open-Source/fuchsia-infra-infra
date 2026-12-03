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

`casfs-tree push -dir <dir> -rbe-instance <instance>` walks a directory, uploads the files not already in
CAS plus the RBETree blob, and prints the RBETree's CAS digest
(`<sha256>/<size>`). `-exclude` (repeatable) omits paths; `-trust-reproxy-xattr`
reuses `user.fuchsia.rbe.digests.sha256` xattrs on clean non-`casfs` build
directories instead of hashing RBE outputs (all RBE outputs must be downloaded,
as in the default `cloudtop` and `infra` RBE modes; text download stubs from
`low_bandwidth_remote` are not supported); `-json-output` writes a summary for
recipes. With `-index <location> -key <key>` (`-key` repeatable),
it also publishes the digest and RBE instance under each key in that tree
index, so consumers can find the tree without knowing either.

`-relocate NAME=<abs path>` (repeatable; a bare `NAME` uses `$NAME`) records
the path under that name in the tree, along with the files that contain any of
the recorded paths, so that `materialize` can move them. Names are labels that
producer and consumer agree on; `casfs-tree` gives them no meaning. `push`
searches the files it hashes itself, in the same pass that hashes them. Only
text files (no NUL byte in the first 32 KiB) are relocated, whatever their size;
`push` warns about binary files that contain a path and lists them in
`-json-output` as `relocation_skipped`. Files whose digest comes from an xattr,
such as RBE outputs, are not read, so they are neither searched nor warned
about. `-relocatable-exclude` (repeatable) skips files that are known not to
matter, such as linker map files, without a warning.

## Consumer

`casfs-tree materialize -digest <digest> -rbe-instance <instance> -dir <dest>`
reads the RBETree blob from that instance's CAS and recreates the tree under
`<dest>` as `casfs` stubs and symlinks. Files matching a repeatable `-eager`
pattern are downloaded instead, and `-clamp-mtime` sets one mtime on
everything created. On a disk that isn't `casfs`, `-eager '*'` downloads
everything.

For trees pushed with `-relocate`, `materialize -relocate NAME=<abs path>`
(same form) replaces the path recorded under each name with the one given, in
the files that contain them (they are downloaded, not stubbed) and at the start
of absolute symlink targets. Where recorded paths overlap, the longest match is
replaced. Every name the tree records must be given, or `materialize` fails;
names it doesn't record are ignored, and trees pushed without `-relocate` are
materialized as is.

`casfs-tree materialize -key <key> -index <location> ...` looks the tree up by
key instead, and takes the RBE instance from the index rather than from
`-rbe-instance`. It tries each `-index` in the order given (most trusted first)
and uses the first tree that is valid and whose blobs are all still in its
instance's CAS, reporting the indexes it skipped on stderr. If there is no such
tree, it exits with code 3 rather than 1, so callers can fall back without
parsing stderr. `-json-output` writes a summary: the tree digest, the index
and RBE instance it came from, entry and byte counts, the relocation
variables the tree records, the number of relocated files, and the duration.

## Tree indexes

A tree index maps keys, such as a GI revision plus build configuration, to an
RBETree digest and the RBE instance whose CAS holds it, e.g.
`{"tree_digest":"<sha256>/<size>","rbe_instance":"projects/rbe-fuchsia-prod/instances/default"}`.
Locations:

* `gs://<bucket>[/<prefix>]`: one small JSON object per key, at
  `<prefix>/<key>`. Requests use the same credentials as RBE CAS, so no other
  tool (`gcloud`, `gsutil`) is needed.
* `file:///<dir>`: one JSON file per key under `<dir>`, for tests and local use.

`casfs-tree list -index <location> [-prefix <key prefix>]` prints the keys
published in an index, for example every configuration published for a
revision. For a `gs://` index, this needs permission to list objects there.

Each producer (CI, TBI, a developer team) publishes to its own prefix, and IAM
on the bucket or on a [managed folder](https://cloud.google.com/storage/docs/managed-folders)
at that prefix decides who can write there. Consumers choose which producers to
trust by which `-index` locations they pass, so a producer can't change the
trees that consumers resolve from another producer's index.

`casfs` fetches stubs through `cacheman`'s RBE instance, so on a `casfs` mount
only trees in that instance work as stubs; a tree from another instance needs
`-eager '*'`.

Run `casfs-tree help <command>` for flags.

## Example: pre-warming out/

The producer, after a clean build:

```
casfs-tree push -rbe-instance projects/rbe-fuchsia-prod/instances/default \
  -dir out/default -allow-external-symlinks \
  -index gs://fuchsia-casfs-tree-index/ci -key gi/<integration revision>/fuchsia.x64 \
  -exclude .ninja_lock -exclude _build_logs -exclude bazel_logs \
  -exclude 'gen/build/bazel/output_base/server' \
  -relocate FUCHSIA_DIR -relocate FUCHSIA_BUILD_DIR -relocatable-exclude '*.map' \
  -json-output push.json
```

The consumer, in a casfs workspace:

```
casfs-tree materialize \
  -key gi/<integration revision>/fuchsia.x64 \
  -index gs://fuchsia-casfs-tree-index/ci -index gs://fuchsia-casfs-tree-index/tbi \
  -dir out/default -allow-external-symlinks \
  -eager '*.ninja' -eager '*.ninja.d' -eager .ninja_deps -eager .ninja_log \
  -relocate FUCHSIA_DIR -relocate FUCHSIA_BUILD_DIR \
  -clamp-mtime now
```

* `-allow-external-symlinks`: `out/` links into `../../src` and `../../prebuilt`.
* `-eager` the Ninja build-graph files: Ninja reads them single-threaded at
  startup, so leaving them as stubs stalled the first build for 13 minutes on
  a 96-core host.
* `-clamp-mtime`: one mtime newer than the sources, so Ninja treats the
  restored outputs as up to date.
* `-relocate`: the checkout and build directory paths usually differ from the
  producer's, and some files in `out/` embed them. Both sides pass the same
  names; here the values come from `$FUCHSIA_DIR` and `$FUCHSIA_BUILD_DIR`.

## Example: on-demand prebuilts

The producer (for example, the roller that pins a new CIPD package instance)
exports the instance as plain files, without `.cipd/` symlinks, and publishes
its tree under the package and instance:

```
echo 'fuchsia/third_party/clang/linux-amd64 <instance_id>' > ensure.txt
cipd export -root clang -ensure-file ensure.txt
casfs-tree push -rbe-instance projects/rbe-fuchsia-prod/instances/default \
  -dir clang \
  -index gs://fuchsia-casfs-tree-index/ci \
  -key cipd/fuchsia/third_party/clang/linux-amd64/<instance_id>
```

The consumer, in a casfs workspace:

```
casfs-tree materialize \
  -key cipd/fuchsia/third_party/clang/linux-amd64/<instance_id> \
  -index gs://fuchsia-casfs-tree-index/ci \
  -dir prebuilt/third_party/clang/linux-x64
```

* The key is the CIPD package and instance ID, so a tree is published once per
  instance and never changes; republishing the same tree writes nothing.
* Prebuilt entries don't expire, so packages that rarely roll stay available.
  If CAS has evicted some of a tree's blobs, `materialize` skips that tree and
  tries the next `-index`, failing if none is left; pushing the instance again
  uploads the missing blobs.
* If `materialize` finds no usable tree (exit code 3), the caller falls back to
  fetching the package with CIPD.

## Distribution

Like the other tools in `cmd/`, `casfs-tree` is built and published to CIPD by
the `infra/infra` tools builder; `fuchsia.git` pins it in
`manifests/prebuilts`.
