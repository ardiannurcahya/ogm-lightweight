# Install OGM Lightweight

OGM Lightweight can run as a prebuilt server executable, a Docker container,
or directly from source. It is a background server, not a desktop GUI.

## Supported Release Targets

Tagged release workflows build these targets:

| Operating system | Architectures                    | Archive   |
| ---------------- | -------------------------------- | --------- |
| Linux            | AMD64, ARM64                     | `.tar.gz` |
| macOS            | Intel AMD64, Apple Silicon ARM64 | `.tar.gz` |
| Windows          | AMD64, ARM64                     | `.zip`    |

Select AMD64 for most Intel/AMD computers and ARM64 for Apple Silicon,
Windows-on-ARM, Raspberry Pi, and other 64-bit ARM devices. Verify the device
architecture before downloading.

Release archives are checksummed but are not currently documented as
code-signed or notarized. A checksum verifies downloaded bytes; it is not a
publisher signature.

The commands below use `v0.1.0` as an example. Replace it with a version that
actually appears on the repository's GitHub Releases page.

## Linux Prebuilt Binary

Set the release and architecture, then download the archive and checksums:

```bash
VERSION=v0.1.0
ARCH=amd64
PACKAGE="ogm-lightweight-${VERSION}-linux-${ARCH}"
curl --fail --location --remote-name \
  "https://github.com/ardiannurcahya/ogm-lightweight/releases/download/${VERSION}/${PACKAGE}.tar.gz"
curl --fail --location --remote-name \
  "https://github.com/ardiannurcahya/ogm-lightweight/releases/download/${VERSION}/SHA256SUMS"
grep " ${PACKAGE}.tar.gz$" SHA256SUMS | sha256sum --check
tar -xzf "${PACKAGE}.tar.gz"
```

Install for the current user and create local configuration/data directories:

```bash
install -d "$HOME/.local/bin" \
  "$HOME/.config/ogm-lightweight" \
  "$HOME/.local/share/ogm-lightweight"
install -m 0755 "${PACKAGE}/ogm-lightweight" "$HOME/.local/bin/ogm-lightweight"
install -m 0600 "${PACKAGE}/config.example.json" \
  "$HOME/.config/ogm-lightweight/config.json"
```

Edit `database.path` in the installed configuration to an absolute path such
as `/home/your-user/.local/share/ogm-lightweight/memory.db`. OGM Lightweight
creates the database file, but the parent directory must already exist.

Run it:

```bash
"$HOME/.local/bin/ogm-lightweight" \
  -config "$HOME/.config/ogm-lightweight/config.json"
```

## macOS Prebuilt Binary

Use `amd64` for Intel Macs and `arm64` for Apple Silicon:

```bash
VERSION=v0.1.0
ARCH=arm64
PACKAGE="ogm-lightweight-${VERSION}-darwin-${ARCH}"
curl --fail --location --remote-name \
  "https://github.com/ardiannurcahya/ogm-lightweight/releases/download/${VERSION}/${PACKAGE}.tar.gz"
curl --fail --location --remote-name \
  "https://github.com/ardiannurcahya/ogm-lightweight/releases/download/${VERSION}/SHA256SUMS"
grep " ${PACKAGE}.tar.gz$" SHA256SUMS | shasum -a 256 --check
tar -xzf "${PACKAGE}.tar.gz"
```

Install for the current user:

```bash
install -d "$HOME/.local/bin" \
  "$HOME/Library/Application Support/OGM Lightweight/data"
install -m 0755 "${PACKAGE}/ogm-lightweight" "$HOME/.local/bin/ogm-lightweight"
install -m 0600 "${PACKAGE}/config.example.json" \
  "$HOME/Library/Application Support/OGM Lightweight/config.json"
```

Edit `database.path` to an absolute path inside
`~/Library/Application Support/OGM Lightweight/data`. JSON does not expand
`~`, so write the complete `/Users/your-user/...` path.

Run it:

```bash
"$HOME/.local/bin/ogm-lightweight" \
  -config "$HOME/Library/Application Support/OGM Lightweight/config.json"
```

Because release signing/notarization is not currently promised, macOS may
require explicit user approval for the downloaded binary. Verify the checksum
first and use the operating system's per-application approval flow. Do not
disable Gatekeeper globally.

## Windows Prebuilt Binary

Use PowerShell. Replace the version and architecture when needed:

```powershell
$Version = "v0.1.0"
$Arch = "amd64"
$Package = "ogm-lightweight-$Version-windows-$Arch"
$BaseUrl = "https://github.com/ardiannurcahya/ogm-lightweight/releases/download/$Version"
Invoke-WebRequest "$BaseUrl/$Package.zip" -OutFile "$Package.zip"
Invoke-WebRequest "$BaseUrl/SHA256SUMS" -OutFile "SHA256SUMS"
```

Verify the downloaded archive against `SHA256SUMS`:

```powershell
$ChecksumLine = Get-Content .\SHA256SUMS |
  Where-Object { $_.Trim().EndsWith(" $Package.zip") } |
  Select-Object -First 1
if (-not $ChecksumLine) { throw "Archive is missing from SHA256SUMS" }
$Expected = ($ChecksumLine -split '\s+')[0].ToLowerInvariant()
$Actual = (Get-FileHash -Algorithm SHA256 ".\$Package.zip").Hash.ToLowerInvariant()
if ($Actual -ne $Expected) { throw "SHA-256 checksum mismatch" }
```

Install under the current user's local application data:

```powershell
$InstallRoot = Join-Path $env:LOCALAPPDATA "OGM Lightweight"
$BinDir = Join-Path $InstallRoot "bin"
$DataDir = Join-Path $InstallRoot "data"
New-Item -ItemType Directory -Force -Path $BinDir, $DataDir | Out-Null
Expand-Archive ".\$Package.zip" -DestinationPath ".\release"
Copy-Item ".\release\$Package\ogm-lightweight.exe" $BinDir
$ConfigPath = Join-Path $InstallRoot "config.json"
Copy-Item ".\release\$Package\config.example.json" $ConfigPath
```

Edit `database.path` in `config.json` to an absolute path. Forward slashes are
valid in the JSON value, for example
`C:/Users/your-user/AppData/Local/OGM Lightweight/data/memory.db`.

Run it:

```powershell
$Executable = Join-Path $BinDir "ogm-lightweight.exe"
& $Executable -config $ConfigPath
```

Windows SmartScreen may warn about an unsigned executable. Verify the checksum
and approve only the specific verified binary; do not disable SmartScreen
globally.

## Docker Compose

Clone a tagged revision when operating a stable installation. Replace the
example version with an available release:

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
git checkout v0.1.0
docker compose config --quiet
docker compose up -d --build
```

The image runs as a non-root `memory` user and stores SQLite under `/data` in
the `memory-data` named volume. The container listens on port 8080. The bundled
Compose file publishes it only on the host loopback interface:

```yaml
ports:
  - "127.0.0.1:8080:8080"
```

OGM Lightweight requires bearer authentication for protected REST and MCP
operations, but does not provide built-in TLS. Keep the default loopback bind or
place it behind a carefully configured TLS reverse proxy; do not publish plain
HTTP to an untrusted network.

## Run From Source

Requirements: Git and Go 1.26 or newer.

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
go build -trimpath -o ./bin/ogm-lightweight ./cmd/server
./bin/ogm-lightweight -config config.example.json
```

On Windows PowerShell:

```powershell
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
Set-Location .\ogm-lightweight
go build -trimpath -o .\bin\ogm-lightweight.exe .\cmd\server
.\bin\ogm-lightweight.exe -config .\config.example.json
```

Source builds are suitable for development. Tagged GitHub release artifacts
are the reproducible distribution path.

## Verify Any Installation

POSIX shell:

```bash
curl --fail http://127.0.0.1:8080/health
curl --fail http://127.0.0.1:8080/ready
```

Windows PowerShell:

```powershell
Invoke-RestMethod http://127.0.0.1:8080/health
Invoke-RestMethod http://127.0.0.1:8080/ready
```

Both checks must succeed before treating the instance as operational.
