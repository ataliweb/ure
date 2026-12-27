# Windows Installation

Universal Recovery Engine (URE) builds as a pure static Windows executable (`bin\ure.exe`) using `CGO_ENABLED=0`, eliminating any requirement for Visual Studio Build Tools, MSVC, MinGW, or GCC.

## 1. Prerequisites

- Windows 10/11 or Windows Server 2019/2022 (`amd64` or `arm64`).
- PowerShell 5.1+ or PowerShell 7+.
- Go `1.26+` (if building from source).

Check your Go version:

```powershell
go version
```

## 2. Build from Source (PowerShell)

```powershell
git clone https://github.com/universal-recovery-engine/ure.git
cd ure
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o bin\ure.exe .\cmd\ure
.\bin\ure.exe version
```

If cross-compiling for Windows ARM64:

```powershell
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "arm64"
go build -trimpath -o bin\ure-windows-arm64.exe .\cmd\ure
```

## 3. Add `ure.exe` to Your User `PATH`

Create a dedicated tools directory and copy the binary:

```powershell
New-Item -ItemType Directory -Force -Path "$env:LOCALAPPDATA\URE\bin" | Out-Null
Copy-Item .\bin\ure.exe "$env:LOCALAPPDATA\URE\bin\ure.exe" -Force

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($userPath -notlike "*$env:LOCALAPPDATA\URE\bin*") {
    [Environment]::SetEnvironmentVariable(
        "Path",
        "$userPath;$env:LOCALAPPDATA\URE\bin",
        "User"
    )
}
```

Open a **new** PowerShell window and verify:

```powershell
ure version
```

## 4. Verify Checksums for Downloaded Releases

`SHA256SUMS.txt` lists the release archives, so check the `.zip` before unpacking it, not `ure.exe` (use `arm64` on ARM):

```powershell
$version = "0.1.0"
$name = "ure_${version}_windows_amd64"
$base = "https://github.com/universal-recovery-engine/ure/releases/download/v$version"
Invoke-WebRequest "$base/$name.zip" -OutFile "$name.zip" -UseBasicParsing
Invoke-WebRequest "$base/SHA256SUMS.txt" -OutFile SHA256SUMS.txt -UseBasicParsing

$expected = ((Select-String -Path SHA256SUMS.txt -SimpleMatch "$name.zip").Line -split '\s+')[0]
$actual = (Get-FileHash "$name.zip" -Algorithm SHA256).Hash
if (-not $expected -or $actual -ne $expected) { throw "Checksum mismatch: do not use $name.zip" }

Expand-Archive "$name.zip" -DestinationPath .
& ".\$name\ure.exe" version
```

Then copy `ure.exe` to your tools directory as in step 3.

## 5. Windows-Specific Operational Notes

1. **PowerShell 5.1 Command Chaining**: Avoid `&&` in Windows PowerShell 5.1; separate commands with `;` and check `$LASTEXITCODE` explicitly (matching URE's `0..7` exit codes).
2. **Open File Handles & Antivirus Locking**: Windows prevents renaming/replacing files that are held open with exclusive sharing modes (for example, an active SQLite database connection or an IDE indexer). Close database handles before executing recovery and consider excluding `<storage>\staging\` and `<storage>\objects\` from aggressive real-time AV lock contention if measured latency spikes.
3. **NTFS Permissions & Symlinks**: Creating symbolic links without Developer Mode or elevated privileges fails on Windows. URE's canonical path confinement enforces strict boundary checks across both POSIX paths and Windows drive-letter/UNC paths.
4. **Storage Placement**: URE copies every restored file next to its target and renames it there, so each file is replaced atomically whether or not `--storage` is on the same NTFS volume.
5. **Sensitive Files (`api.token`, `ed25519.key`)**: Restrict directory ACLs on `<storage>` to your user account or service principal:

```powershell
icacls ".\.ure" /inheritance:r /grant:r "${env:USERNAME}:(OI)(CI)F"
```

## 6. Running `ure serve` Locally

```powershell
$env:URE_STORAGE = "C:\projects\myapp\.ure"
ure init
ure serve --addr 127.0.0.1:8420
```

In another PowerShell window, test health:

```powershell
Invoke-RestMethod http://127.0.0.1:8420/v1/healthz
```

Expected output:

```text
ok
--
True
```
