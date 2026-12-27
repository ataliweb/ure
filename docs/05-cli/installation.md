# CLI Installation & Shell Verification

The `ure` CLI is the primary operational interface for Universal Recovery Engine, distributed as a single static binary (`bin/ure` on Linux/macOS, `bin/ure.exe` on Windows).

For platform-specific build and installation instructions, see:
- [Linux Installation](../02-getting-started/linux-installation.md)
- [Windows Installation](../02-getting-started/windows-installation.md)
- [macOS Installation](../02-getting-started/macos-installation.md)
- [Docker Installation](../02-getting-started/docker-installation.md)

## Quick Verification

After placing `ure` on your `PATH`, verify execution, protocol version, and exit code:

```bash
ure version
ure version --json
echo $?
```

On Windows PowerShell:

```powershell
ure version
ure version --json
$LASTEXITCODE
```

Expected exit code: `0`.

## Global Flags Supported Everywhere

Global flags are accepted anywhere in the command arguments (before or after subcommands):

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--storage <dir>` | — | `./.ure` (or `URE_STORAGE`) | Path to the URE workspace storage directory |
| `--json` | — | `false` | Emit strictly machine-readable JSON to `stdout` |
| `--quiet` | `-q` | `false` | Suppress non-essential human output |
| `--verbose` | `-v` | `false` | Emit verbose structured diagnostics to `stderr` |

## Verifying Binary Integrity

Before deploying `ure` in CI/CD or production rescue hosts, verify the downloaded release archive. `SHA256SUMS.txt` lists the archives (such as `ure_0.1.0_linux_amd64.tar.gz`), not the binaries inside them, so do this before unpacking, in the directory that holds both files:

```bash
# Linux
sha256sum -c SHA256SUMS.txt --ignore-missing

# macOS
shasum -a 256 -c SHA256SUMS.txt --ignore-missing
```

```powershell
# Windows PowerShell
(Get-FileHash .\ure_0.1.0_windows_amd64.zip -Algorithm SHA256).Hash
Select-String -Path .\SHA256SUMS.txt -SimpleMatch "ure_0.1.0_windows_amd64.zip"   # must show the same digest
```

The platform guides above contain the complete download, verification and signature steps.
