# Third-Party Notices

OmniForge itself is GPL-3.0 (see `LICENSE`). It bundles the third-party
tools below under `internal/core/toolset/assets/`. Each component keeps its
upstream license; this file records what they are and where their source is.

## erofs-tools-v1.9.4-cygwin64.zip

`mkfs.erofs`, `extract.erofs`, `fsck.erofs`, `dump.erofs` from
[erofs-utils](https://git.kernel.org/pub/scm/fs/erofs/erofs-utils.git/)
(GPL-2.0-or-later), plus the Cygwin runtime DLL
([LGPL-3.0-or-later with the Cygwin linking exception](https://cygwin.com/licensing.html)).

## ext4-tools-win64.zip

- `e2fsprogs.exe` (mke2fs / e2fsck): e2fsprogs v1.47.4 built by
  [unpins](https://github.com/unpins/e2fsprogs/releases/tag/v1.47.4-1);
  source at <https://github.com/tytso/e2fsprogs/tree/v1.47.4>.
- `debugfs.exe` and Cygwin DLLs: Cygwin e2fsprogs 1.44.5-1;
  package source at <https://cygwin.com/packages/summary/e2fsprogs.html>,
  Cygwin runtime source and linking exception at
  <https://cygwin.com/licensing.html>.
- e2fsprogs is GPL-2.0 / LGPL-2.0 depending on component. Full provenance
  is in `NOTICE.txt` and `CYGWIN-SOURCE.md` inside the zip.

## partition-tools-android15-r25-win32.zip

`lpmake` and `lpdumps` built by Rprop from AOSP Android 15
(tag `android-15.0.0_r25`), Apache License 2.0. The zip contains
`LICENSE-Apache-2.0.txt`, `NOTICE.txt` and the build patches.
Upstream: <https://android.googlesource.com/platform/system/extras/+/refs/tags/android-15.0.0_r25/partition_tools/>

## Go and frontend dependencies

Go module dependencies are listed in `go.mod` / `go.sum`; after
`go mod vendor` each module's license file is present in `vendor/`.
Local modifications to dependencies are recorded in `patches/`.
Frontend dependencies are listed in `frontend/package.json` /
`frontend/package-lock.json`.
