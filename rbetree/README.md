# rbetree

`rbetree` snapshots a directory tree into RBE CAS and recreates it on another
machine as lazy `casfs` stubs: 0-byte files whose bytes `casfs` fetches from CAS
on first read.

It's an extraction of the RBETree code that `jiri` already uses to give every
ABFS workspace its `prebuilt/` directory, so the same code can also pre-warm a
new workspace's build output directory (`out/`).

Design: [Pre-warmed out/ for ABFS workspaces with RBETree](https://docs.google.com/document/d/1ZBFOP4qpcCni4NZ9F2deHuZKKitJSYbtPcdjUZ1W24M/edit?resourcekey=0-OEpAE5JrhNyzeqpBGEYqTA).

## Concepts

* **RBETree:** a JSON manifest of a directory tree's files, symlinks and
  directories. Each file entry records its RBE CAS digest (SHA-256 and size)
  and mode. The manifest itself is stored in RBE CAS (optionally
  zstd-compressed), so one digest names the whole tree.
* **Tree index:** an RBETree digest and the RBE instance that holds it can be
  published under a key (for example a GI revision plus build configuration)
  in a tree index (`OpenIndex()`): a GCS bucket prefix that one producer can
  write and consumers can read. `FetchTreeByKey()` looks a key up in several
  indexes, most trusted first, so a client can find a tree without already
  knowing its digest or instance.
* **casfs stubs:** on an ABFS (`casfs`) mount, materializing a tree creates
  each file as an empty inode with its digest in the `casfs.ari_size` extended
  attribute instead of downloading it. Snapshotting reads existing `casfs`
  digest xattrs, so files that are already stubs (such as virtualized RBE
  outputs) are recorded without being read.

## How a tree moves

### Producer

* `Push()` snapshots a directory via `BuildTree()`, then uploads the encoded
  RBETree as one CAS blob (optionally zstd-compressed), together with the file
  blobs it references that aren't already in CAS. Like an ABFS deeptree, the
  RBETree describes the whole tree in one blob: it contains directory nodes and
  file leaf nodes whose names give each file's path, so it can omit the CAS
  digests of directories. `Push()` returns the CAS digest of the RBETree blob.

### Consumer

* `FetchAndMaterialize()` reads the RBETree blob from CAS by digest, decodes
  and validates it, and creates the tree. File contents stay in CAS until
  `casfs` reads them, except files selected with `DirectDownload`.

## Compatibility

The RBETree JSON schema is the one `jiri` writes today, so trees written by
either tool can be read by the other. The two share the format, not the code.

## Users

* [`cmd/casfs-tree`](../cmd/casfs-tree): CLI for pushing and materializing trees.
