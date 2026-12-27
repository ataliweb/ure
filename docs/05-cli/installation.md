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

Before deploying `ure` in CI/CD or production rescue hosts, validate the published SHA-256 checksum against the release artifact:

```bash
# Linux
sha256sum -c checksums.txt --ignore-missing

# macOS
shasum -a 256 -c checksums.txt --ignore-missing
```

```powershell
# Windows PowerShell
Get-FileHash .\bin\ure.exe -Algorithm SHA256
```
