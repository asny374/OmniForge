# Contributing

## Build and test

Windows 11 x64, Go (see `go.mod`), Node.js LTS and Git are required.

```powershell
git clone https://github.com/asny374/OmniForge.git
cd OmniForge
.\scripts\test.ps1
.\scripts\build.ps1
```

The scripts prepare `vendor/` automatically: they download Go modules,
run `go mod vendor`, then apply every patch in `patches/`. Do not commit
`vendor/`, `.toolchain/`, `frontend/node_modules/` or `frontend/dist/`.

## Dependency patches

If a change needs a modified Go dependency, edit the code in `vendor/`,
then record the diff as a new file in `patches/` (paths relative to the
repo root, e.g. `vendor/github.com/...`). The build and test scripts apply
all patches on a fresh clone; a patch that neither applies nor is already
applied fails the build.

Before merging any Dependabot PR or Go module upgrade, verify that every
patch under `patches/` still applies cleanly against a fresh `vendor/`
(delete `vendor/` and run `.\scripts\test.ps1` and `.\scripts\build.ps1`),
updating the affected patch files if upstream code moved.

## Pull requests

- Keep changes focused; describe what changed and how it was tested.
- Run `.\scripts\test.ps1` and the frontend node tests in `frontend/`
  before submitting.
- Do not include firmware images, keys, logs with personal data, or
  `OmniForge_Data/` in commits or issue reports.
