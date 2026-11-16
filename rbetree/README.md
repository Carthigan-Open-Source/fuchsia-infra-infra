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
* **Pointer map:** an RBETree digest can be published under a key (for example
  a CIPD instance, or a GI revision plus build configuration) in the ABFS
  server's map, via the local `cacheman` daemon, so a client can find a tree
  without already knowing its digest.
* **casfs stubs:** on an ABFS (`casfs`) mount, materializing a tree creates
  each file as an empty inode with its digest in the `casfs.ari_size` extended
  attribute instead of downloading it. Snapshotting reads existing `casfs`
  digest xattrs, so files that are already stubs (such as virtualized RBE
  outputs) are recorded without being read.

## Compatibility

The RBETree JSON schema and pointer encoding are the ones `jiri` writes today,
so trees written by either implementation can be read by the other. `jiri` will
import this package rather than keep its own copy.

## Users

* [`cmd/casfs-tree`](../cmd/casfs-tree): CLI for pushing and materializing trees.
* `jiri`: `prebuilt/` packages on ABFS workspaces.
