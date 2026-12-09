# rbetree

`rbetree` snapshots a directory tree into RBE CAS and recreates it on another
machine as lazy `casfs` stubs: 0-byte files whose bytes `casfs` fetches from CAS
on first read.

It's an extraction of the RBETree code that `jiri` already uses to give every
ABFS workspace its `prebuilt/` directory, so the same code can also pre-warm a
new workspace's build output directory (`out/`).

Design: [Pre-warmed out/ for ABFS workspaces with RBETree](https://docs.google.com/document/d/1ZBFOP4qpcCni4NZ9F2deHuZKKitJSYbtPcdjUZ1W24M/edit?resourcekey=0-OEpAE5JrhNyzeqpBGEYqTA).

## Concepts

* **Manifest:** a self-contained, zstd-compressed `RBETree` protobuf
  ([`rbetreepb/rbetree.proto`](rbetreepb/rbetree.proto)) recording the RBE
  instance whose CAS holds the tree's files, the tree as a standard REAPI v2
  `Tree` (each file's SHA-256, size and mode; directories referenced by
  digest; files that are hard links to one inode share a `hardlink_group`
  node property), and an optional relocation block. `MarshalManifest()` and
  `UnmarshalManifest()` encode and decode it.
* **Index:** manifests are stored at URLs, `gs://<bucket>/<object>` or
  `file:///<path>` (`OpenIndex()`). Each producer writes under a prefix that
  only it can write. `FetchManifest()` tries several URLs, most trusted first,
  and returns the first manifest whose blobs are all still in CAS.
* **casfs stubs:** on an ABFS (`casfs`) mount, materializing a tree creates
  each file as an empty inode with its digest in the `casfs.ari_size` extended
  attribute instead of downloading it. Snapshotting reads existing `casfs`
  digest xattrs, so files that are already stubs (such as virtualized RBE
  outputs) are recorded without being read.

## How a tree moves

### Producer

* `Push()` snapshots a directory via `BuildTree()`, uploads the file blobs that
  aren't already in CAS, and returns the encoded manifest, which the caller
  writes to one or more URLs with `Index.Write()`.

### Consumer

* `FetchManifest()` reads and validates a manifest, checks that CAS still has
  every file blob, and `Materialize()` creates the tree. File contents stay in
  CAS until `casfs` reads them, except files selected with `DirectDownload`.

## Users

* [`cmd/casfs-tree`](../cmd/casfs-tree): CLI for pushing and materializing trees.
