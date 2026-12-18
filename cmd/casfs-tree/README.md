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

`casfs-tree push -dir <dir> -rbe-instance <instance> -url <url>` walks a
directory, uploads the files not already in that instance's CAS, writes a
manifest of the tree to `-url` (repeatable: the same manifest goes to every
URL), and prints the digest of the tree's root directory (`<sha256>/<size>`).
`-exclude` (repeatable) omits paths; `-metadata-file` embeds an arbitrary JSON
object (at most 1 MiB) verbatim as manifest metadata, covered by the manifest's
SHA-256 and returned in `push`, `promote`, and `materialize` `-json-output` as
`metadata`; `-trust-reproxy-xattr`
reuses `user.fuchsia.rbe.digests.sha256` xattrs on clean non-`casfs` build
directories instead of hashing RBE outputs (all RBE outputs must be downloaded,
as in the default `cloudtop` and `infra` RBE modes; text download stubs from
`low_bandwidth_remote` are not supported); `-json-output` writes a summary,
including the manifest's SHA-256 (`manifest_sha256`) so that whoever promotes
a staged manifest can check it is the one that was pushed.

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

`casfs-tree materialize -url <url> -dir <dest>` reads the manifest at `-url`
and recreates the tree under `<dest>` as `casfs` stubs and symlinks, with
blobs from the RBE instance that the manifest records, preserving hardlink
groups recorded by `push` (so hardlinked `.build-id` debug symbols keep
`st_nlink >= 2` without hydrating stubs). Files matching a
repeatable `-eager` pattern are downloaded instead, and `-clamp-mtime` sets
one mtime on everything created. On a disk that isn't `casfs`, `-eager '*'`
downloads everything.

For trees pushed with `-relocate`, `materialize -relocate NAME=<abs path>`
(same form) replaces the path recorded under each name with the one given, in
the files that contain them (they are downloaded, not stubbed) and at the start
of absolute symlink targets. Where recorded paths overlap, the longest match is
replaced. Every name the tree records must be given, or `materialize` fails;
names it doesn't record are ignored, and trees pushed without `-relocate` are
materialized as is.

`-url` is repeatable: `materialize` tries each URL in the order given (most
trusted first) and uses the first manifest that exists, is valid, and whose
blobs are all still in its instance's CAS, reporting the URLs it skipped on
stderr. With `-manifest-sha256 <64 lowercase hex>` (only valid with a single
`-url`), `materialize` hashes the exact manifest bytes read before parsing and
treats a digest mismatch as an unusable URL, printing expected vs actual on
stderr. If no `-url` is usable, it exits with code 3 rather than 1, so callers
can fall back without parsing stderr. `-json-output` writes a summary: the root
directory digest, the URL and RBE instance it came from, entry and byte
counts, the relocation variables the tree records, the number of relocated
files, any manifest `metadata`, and the duration.

## Manifests

A manifest is one self-contained, zstd-compressed `RBETree` protobuf
([`rbetree.proto`](../../rbetree/rbetreepb/rbetree.proto)): the RBE instance
whose CAS holds the files, the tree as a standard REAPI `Tree`, the
optional relocation block, and optional producer-defined JSON metadata. Nothing
else points at it, so a manifest can't
drift from an index entry, and it expires with its URL under GCS lifecycle
rules. URLs:

* `gs://<bucket>/<object>`: requests use the same credentials as RBE CAS, so no
  other tool (`gcloud`, `gsutil`) is needed.
* `file:///<path>`: a local file, for tests and local use.

`casfs-tree list -url <URL prefix>` prints the manifest URLs under a prefix,
for example every configuration published for a revision. For `gs://`, this
needs permission to list objects there. `casfs-tree cat -url <url>` writes the
exact bytes of an object (up to 1 MiB) to stdout, exiting with code 3 if the
object does not exist and using the same credential flags as `list`.
`casfs-tree inspect -url <url>` prints a manifest as JSON with its directory
tree resolved into nested directories, files, and symlinks; `-metadata-only`
prints only its metadata JSON object (`{}` if absent), without decoding the
tree.

Each producer writes under its own prefix, and IAM on the bucket or on a
[managed folder](https://cloud.google.com/storage/docs/managed-folders) at that
prefix decides who can write there. Consumers choose which producers to trust
by which `-url`s they pass.

`casfs` fetches stubs through `cacheman`'s RBE instance, so on a `casfs` mount
only trees in that instance work as stubs; a tree from another instance needs
`-eager '*'`.

Run `casfs-tree help <command>` for flags.

## Example: pre-warming out/

The producer, after a clean build, stages its manifest for promotion to
`tbi/out/<integration revision>/fuchsia.x64.pb.zst`:

```
casfs-tree push -rbe-instance projects/rbe-fuchsia-prod/instances/default \
  -dir out/fuchsia.x64 -allow-external-symlinks \
  -url gs://fuchsia-casfs-tree-index/dev/out/<staging id>/fuchsia.x64.pb.zst \
  -exclude .ninja_lock -exclude _build_logs -exclude bazel_logs \
  -exclude 'gen/build/bazel/output_base/server' \
  -relocate FUCHSIA_DIR -relocate FUCHSIA_BUILD_DIR -relocatable-exclude '*.map' \
  -json-output push.json
```

The consumer, in a casfs workspace:

```
casfs-tree materialize \
  -url gs://fuchsia-casfs-tree-index/tbi/out/<integration revision>/fuchsia.x64.pb.zst \
  -dir out/fuchsia.x64 -allow-external-symlinks \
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

The producer publishes a pinned CIPD package instance under the package's
checkout path and instance ID:

```
casfs-tree import-cipd -rbe-instance projects/rbe-fuchsia-prod/instances/default \
  -cipd-package fuchsia/third_party/clang/linux-amd64 -cipd-instance-id <instance_id> \
  -url gs://fuchsia-casfs-tree-index/tbi/prebuilt/third_party/clang/linux-x64/<instance_id>.pb.zst
```

`import-cipd` fetches the instance with the same credentials as RBE CAS (or
reads `-cipd-archive`), checks the archive against the instance ID and package
name, and publishes the tree that CIPD deploys: every file but `.cipdpkg/`,
including the package's version file. It reads files straight from the
archive without extracting it, uploads every missing blob before it creates
the manifest, and never overwrites a manifest.

The consumer, in a casfs workspace:

```
casfs-tree materialize \
  -url gs://fuchsia-casfs-tree-index/tbi/prebuilt/third_party/clang/linux-x64/<instance_id>.pb.zst \
  -dir prebuilt/third_party/clang/linux-x64
```

* The URL names the instance, so a manifest is written once per instance and
  never changes; importing the instance again writes nothing and doesn't fetch
  it.
* If CAS has evicted some of a tree's blobs, `materialize` skips that manifest
  and tries the next `-url`, failing with exit code 3 if none is left;
  `import-cipd -verify-cas` uploads the missing blobs again, after checking that
  the instance still has the manifest's tree. On exit code 3, the caller falls
  back to fetching the package with CIPD.

## Distribution

Like the other tools in `cmd/`, `casfs-tree` is built and published to CIPD by
the `infra/infra` tools builder; `fuchsia.git` pins it in
`manifests/prebuilts`.
