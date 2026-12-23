<#
.SYNOPSIS
  Windows 原生版 npm/scripts/build-platform-packages.sh（逐段 1:1 对齐）。

.DESCRIPTION
  Build per-platform npm packages for forebrain (Windows-native port of
  npm/scripts/build-platform-packages.sh; same order, same messages, same
  failure points).
  Output: npm/dist/<pkg>/  (one dir per platform)
    vendor/{triple}/bin/forebrain{,.exe}
    vendor/{triple}/bin/dict/        (word-segmentation dictionary, read from
                                      beside the binary; see install-dictionary)
    vendor/{triple}/bin/models.json  (model catalog, read from beside the
                                      binary; see install-assets)
    vendor/{triple}/bin/tokenizers/  (bundled tokenizer files, read/installed
                                      from beside the binary; see
                                      install-assets)
    vendor/{triple}/bin/fonts/       (CJK fallback fonts, as install-assets
                                      ships them)
    vendor/{triple}/bin/console-fonts/ (Windows only: the font the TUI's icons
                                      need in a classic console window; see
                                      fetch-console-fonts)
    vendor/{triple}/bin/browser-extension/ (the Chrome extension, copied into
                                      the forebrain home by `forebrain browser
                                      install`; built from editors/chrome here)
    package.json (with os/cpu fields)

  The web UI is rebuilt here by default (the `make ui` recipe, see Build-Ui)
  so every platform binary embeds the current frontend. Set
  $env:FOREBRAIN_SKIP_UI_BUILD = 1 to embed the pkg/gateway/dist already in
  the tree instead (the release pipeline does this: its tag carries the UI
  committed by the release PR).
  The Chrome extension is rebuilt here by default too (the `make chrome`
  recipe, carried out natively: npm ci + node build.mjs in editors/chrome) so
  every platform package ships browser-extension/ beside the binary. Set
  $env:FOREBRAIN_SKIP_CHROME_BUILD = 1 to package the editors/chrome/dist
  already in the tree instead.
  Every platform (including windows/amd64) is built with CGO_ENABLED=1 so the
  weixin silk voice decoder, sqlite, and other cgo features are always present.
  Cross-compiling therefore needs the matching C toolchain; this script honors
  $env:FOREBRAIN_BUILD_TARGETS (default: only the host triple) so local dev
  does not need every C toolchain. For windows/amd64 cross-builds install
  mingw-w64 (provides x86_64-w64-mingw32-gcc) or override
  $env:FOREBRAIN_CC_WINDOWS_AMD64.

  Every target also links the tokenizers static library, fetched per target by
  scripts/fetch-libtokenizers.sh (called below). darwin/linux download a pinned
  prebuilt archive; windows/amd64 is compiled from the pinned Rust source, so a
  windows/amd64 build needs git, cargo, and the x86_64-pc-windows-gnu Rust
  target (added by the fetch script when rustup is present).

  Every target also links the PDFium native library (pkg/pdf), fetched per
  target by scripts/fetch-pdfium.sh (called below) and found at build time
  through PKG_CONFIG_PATH — so the build host needs pkg-config (Windows: an
  MSYS2/mingw64 or pkg-config-lite `pkg-config.exe` on PATH). The shared
  library (libpdfium.{dylib,so} / pdfium.dll) is copied into the package
  beside the binary and the binary is linked with an rpath that reaches it
  there (@loader_path on darwin, $ORIGIN on linux; Windows finds a DLL next to
  the .exe). The CJK fallback fonts are fetched once by
  scripts/fetch-pdfium-fonts.sh and ship as the "fonts" asset. The console font
  (scripts/fetch-console-fonts.sh) is fetched when a windows target is built
  and ships with it alone, as the "console-fonts" asset.

  The VS Code panel extension is packaged here too, by
  scripts/build-vscode-release-ext.sh (webview + host, with its own typecheck
  and tests): one VSIX per platform built above, each carrying that platform's
  vendor/ directory, under editors/vscode/out/. The host platform's VSIX is
  then installed into the local VS Code: one run of this script leaves this
  machine running what this checkout builds, extension included, and a run that
  could not install it fails instead of reporting a package nobody installed. A
  machine that must not touch VS Code (the release runners, a server) says so
  with $env:FOREBRAIN_SKIP_VSCODE_EXT = 1.

  The Chrome extension built above is installed into this machine's forebrain
  home too (`browser install --no-open`, run through the host platform's
  freshly built binary): a run refreshes the copy under
  <home>/browser-extension, the host link and the native-messaging manifests,
  so the browser loads what this checkout built. A machine that must not touch
  the local home (the release runners) says so with
  $env:FOREBRAIN_SKIP_BROWSER_EXT = 1.

  Env:
    FOREBRAIN_VERSION            — package version (default: the VERSION file's content)
    FOREBRAIN_BUILD_TARGETS      — space-separated targets (e.g. "darwin/arm64 linux/amd64 windows/amd64"); default = host
    FOREBRAIN_SKIP_UI_BUILD      — set to 1 to skip the web UI rebuild and embed pkg/gateway/dist as-is
    FOREBRAIN_SKIP_CHROME_BUILD  — set to 1 to reuse editors/chrome/dist as-is instead of
                                   rebuilding the Chrome extension (`make chrome`)
    FOREBRAIN_SKIP_VSCODE_EXT    — set to 1 to leave the VS Code extension alone (no VSIX, no install);
                                   required on a machine with no VS Code CLI to install into
    FOREBRAIN_SKIP_BROWSER_EXT   — set to 1 to leave the local browser extension install alone;
                                   required on the release runners
    FOREBRAIN_CC_WINDOWS_AMD64   — C compiler for windows/amd64 cross-build (default: x86_64-w64-mingw32-gcc)
    FOREBRAIN_CC_LINUX_ARM64     — C compiler for linux/arm64 cross-build (default: aarch64-linux-gnu-gcc)
    FOREBRAIN_CC_LINUX_AMD64     — C compiler override for linux/amd64 cross-build
    FOREBRAIN_CC_DARWIN_ARM64    — C compiler override for darwin/arm64 cross-build
    FOREBRAIN_CC_DARWIN_AMD64    — C compiler override for darwin/amd64 cross-build
    VSCODE_EXTENSIONS_DIR        — where VS Code keeps installed extensions (default: ~/.vscode/extensions);
                                   the install check reads the platform VSIX's vendor/ binary there

.PARAMETER SkipUiBuild
  Same as $env:FOREBRAIN_SKIP_UI_BUILD = 1 (either one skips the UI rebuild).

.PARAMETER SkipChromeBuild
  Same as $env:FOREBRAIN_SKIP_CHROME_BUILD = 1 (either one skips the Chrome
  extension rebuild).

.PARAMETER SkipVscodeExt
  Same as $env:FOREBRAIN_SKIP_VSCODE_EXT = 1 (either one leaves VS Code alone).

.PARAMETER SkipBrowserExt
  Same as $env:FOREBRAIN_SKIP_BROWSER_EXT = 1 (either one leaves the local
  browser extension install alone).

.PARAMETER Version
  Same as $env:FOREBRAIN_VERSION (the environment variable wins when both are
  given, as it does in the .sh).

.PARAMETER Targets
  Same as $env:FOREBRAIN_BUILD_TARGETS: space-separated, e.g. "windows/amd64".

.PARAMETER NodeHome
  Directory holding a Node.js >= 20 `node.exe` to use for the frontend and the
  VS Code extension. Default: the `node` already on PATH when it is >= 20,
  else the first >= 20 among %ProgramFiles%
odejs, nvm's installed versions,
  and `where node`.

.PARAMETER NoPathRefresh
  Leave the process PATH as it is. By default the User PATH is appended to it,
  so a tool installed into it by winget or rustup is found without reopening
  the terminal.

.EXAMPLE
  powershell -NoProfile -ExecutionPolicy Bypass -File npm\scripts\build-platform-packages.ps1 -SkipVscodeExt

.EXAMPLE
  $env:FOREBRAIN_BUILD_TARGETS = "windows/amd64"; $env:FOREBRAIN_SKIP_UI_BUILD = "1"; .\npm\scripts\build-platform-packages.ps1
#>
[CmdletBinding()]
param(
  [switch]$SkipUiBuild,
  [switch]$SkipChromeBuild,
  [switch]$SkipVscodeExt,
  [switch]$SkipBrowserExt,
  [string]$Version = '',
  [string]$Targets = '',
  [switch]$NoPathRefresh,
  [string]$NodeHome = ''
)

# The .sh runs under `set -euo pipefail`; that is the native default here,
# except that a native command's nonzero exit code never throws by itself —
# every external call below is checked explicitly.
$ErrorActionPreference = 'Stop'
# JSON is written with the invariant culture (the .sh's plain string output),
# never a localized number format.
[System.Threading.Thread]::CurrentThread.CurrentCulture = [System.Globalization.CultureInfo]::InvariantCulture

# A winget or rustup install lands on the User PATH, which a shell opened before
# it does not see. The .sh this ports runs in a shell the user has since
# refreshed; this does that refresh itself, but appends: prepending a PATH full
# of %SystemRoot%\system32\*.exe would put the Windows ones ahead of the POSIX
# tools Git Bash resolves from its own /usr/bin (cygpath, tar, ...).
if (-not $NoPathRefresh) {
  $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
  if ($userPath) {
    $env:Path = $env:Path + ';' + $userPath
  }
}

# Every step below is a bash script (cygpath, tar, unzip, sha256sum, the fetch
# scripts), so the run must find a Git Bash even when it is started from a
# plain PowerShell window — one opened before Git was installed, or one whose
# PATH holds only Windows' own tar.exe. Prepended, so Git's cygpath/tar win
# over any same-named Windows tool.
function Add-GitBashToPath {
  $found = Get-Command cygpath -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($found) { return }
  $roots = @()
  foreach ($key in @('ProgramFiles', 'ProgramW6432')) {
    if ([Environment]::GetEnvironmentVariable($key)) { $roots += Join-Path ([Environment]::GetEnvironmentVariable($key)) 'Git' }
  }
  $roots += Join-Path $env:LOCALAPPDATA 'Programs\Git'
  $roots += @('C:\Program Files\Git', 'C:\Program Files (x86)\Git')
  foreach ($root in $roots) {
    $usrBin = Join-Path $root 'usr\bin'
    if (Test-Path -LiteralPath (Join-Path $usrBin 'cygpath.exe') -PathType Leaf) {
      $mingw = Join-Path $root 'mingw64\bin'
      $env:Path = $usrBin + $(if (Test-Path -LiteralPath $mingw) { ';' + $mingw } else { '' }) + ';' + $env:Path
      $env:GIT_INSTALL_ROOT = $root
      return
    }
  }
  Exit-With "Git Bash not found: install Git for Windows, or start this script from Git Bash (it needs bash, cygpath and tar)"
}
Add-GitBashToPath
$bash = Get-Command bash -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $bash) { Exit-With "bash not found: install Git for Windows (it ships bash, cygpath and tar)" }
$script:Bash = $bash.Source

# The frontend (Vite) and pnpm need Node >= 20; a machine may still have an
# older one first on PATH (the .sh runs in whatever shell the user prepared).
# Put a >= 20 node first for every child process - npx/vsce, corepack/pnpm
# and node itself all find it there - or stop before any build with a reason.
function Resolve-NodeHome([string]$Explicit) {
  $candidates = @()
  if ($Explicit) { $candidates += $Explicit }
  if ($env:NODE_HOME) { $candidates += $env:NODE_HOME }
  $onPath = Get-Command node -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($onPath) { $candidates += (Split-Path -Parent $onPath.Source) }
  if ($env:ProgramFiles) { $candidates += (Join-Path $env:ProgramFiles 'nodejs') }
  $nvm = Join-Path $env:APPDATA 'nvm'
  if (Test-Path -LiteralPath $nvm) {
    # nvm-windows keeps the active version as a symlink (or junction); the
    # real folders are v20.x.y under the same directory.
    $candidates += $nvm
    $candidates += (Get-ChildItem -LiteralPath $nvm -Directory -ErrorAction SilentlyContinue |
      Where-Object { $_.Name -match '^v?\d+\.' } |
      Sort-Object Name -Descending |
      ForEach-Object { $_.FullName })
  }
  foreach ($dir in $candidates) {
    $exe = Join-Path $dir 'node.exe'
    if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { continue }
    $raw = (& $exe -v 2>$null | Out-String).Trim()
    # The first candidate that IS >= 20 wins; an older one is skipped, not the
    # whole search (a machine with v16 active and v22 installed).
    if ($raw -match '^v?(\d+)\.' -and [int]$Matches[1] -ge 20) {
      return $dir
    }
  }
  return $null
}

$nodeHome = Resolve-NodeHome $NodeHome
if ($nodeHome) {
  $env:Path = $nodeHome + ';' + $env:Path
} else {
  Exit-With "no Node.js >= 20 found (checked PATH, NODE_HOME, $ProgramFiles
odejs and nvm): the frontend (Vite) and pnpm require it; install Node.js 20+ or pass -NodeHome <dir>"
}

function Write-Err([string]$Message) { [Console]::Error.WriteLine($Message) }
function Write-Out([string]$Message) { [Console]::Out.WriteLine($Message) }
# The .sh's `|| { echo ...; exit 1; }` and bare `exit N`, in one form.
function Exit-With([string]$Message, [int]$Code = 1) {
  if ($Message) { Write-Err $Message }
  exit $Code
}

# Run a step the .sh runs as its own script, through bash on that same script:
# its own error messages stay byte-identical, and this run stops on a nonzero
# exit exactly as `set -e` stops the .sh. A bare `exit` inside a try block
# would skip its finally, so the failure is carried out as an exception and
# the caller ends the run after its own cleanup.
function Invoke-Script([string]$Script, [string[]]$ScriptArgs = @()) {
  $path = Join-Path $script:ROOT_DIR "scripts/$Script"
  & $script:Bash $path @ScriptArgs
  $code = $LASTEXITCODE
  if ($code -ne 0) { throw "step $Script exited $code" }
}

function Resolve-Dir([string]$Path) {
  return (Resolve-Path -LiteralPath $Path).ProviderPath
}

# A path spelled the way Git Bash (and the scripts run through it) spell it.
# $null is returned only when the conversion fails.
function To-UnixPath([string]$Path) {
  $unix = & $script:Bash -c 'cygpath -u -- "$1"' _ $Path
  if ($LASTEXITCODE -ne 0) { return $null }
  return ($unix | Out-String).Trim()
}

# `go env X`: the value, as go prints it.
function Get-GoEnv([string]$Key) {
  $value = & go env $Key
  if ($LASTEXITCODE -ne 0) { Exit-With "go env $Key failed" }
  return $value.Trim()
}

# A text file as bash (and the Go tools reading it) expects it: UTF-8 without
# BOM, LF line endings — what the .sh writes with `cat > ... <<EOF`.
function New-TempTextFile([string]$Text) {
  $file = Join-Path $env:TEMP ("fbp-" + [guid]::NewGuid().ToString('N') + ".tmp")
  [System.IO.File]::WriteAllText($file, ($Text -replace "`r`n", "`n"), (New-Object System.Text.UTF8Encoding $false))
  return $file
}

# The go build of one target, exactly as the .sh spells it: one bash script, so
# CC stays one assignment and PKG_CONFIG_PATH one path even when it holds a
# space. The values are spliced in as shell-quoted literals, not passed as
# arguments: Windows PowerShell drops an argument whose value is the empty
# string (an absent PDFium rpath, an unset CC) and drops an environment
# variable given "", so neither can carry an empty value.
function ConvertTo-ShellLiteral([string]$Value) {
  # '...' needs no expansion; an embedded ' becomes the usual quote escape.
  return "'" + $Value.Replace("'", "'" + "'''" + "'") + "'"
}

# The cgo environment every go step of a target shares: CGO_LDFLAGS must carry
# the PDFium rpath and (on Windows) the MinGW import library, exactly as the
# .sh's CGO_LDFLAGS does, or any tool built from this tree (installdict,
# installassets) links the Rust tokenizers archive without them.
function Get-CgoEnvironment {
  param(
    [Parameter(Mandatory)][string]$PdfiumDir,
    [AllowEmptyString()][string]$PdfiumRpath = '',
    [Parameter(Mandatory)][string]$Goos,
    [Parameter(Mandatory)][string]$Goarch,
    [AllowEmptyString()][string]$CC = ''
  )
  # A Windows build links the Rust-built tokenizers archive, which calls the
  # Windows 8 sync primitives (WaitOnAddress, WakeByAddress*). MinGW's specs
  # pull in libsynchronization.a only for its own import symbols, not for one
  # an archive references, so the link fails unless it is named. The directory
  # comes from the compiler itself: `<prefix>/lib/gcc/<triple>/<ver>/libgcc.a`
  # is `<prefix>/lib`, where the import library lives, wherever mingw-w64 is
  # installed.
  $extraLdflags = ''
  if ($Goos -eq 'windows') {
    $ccProbe = if ($CC) { $CC } else { 'gcc' }
    $libgcc = (& $script:Bash -c '$1 -print-libgcc-file-name' _ $ccProbe 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $libgcc) {
      Exit-With "could not ask $ccProbe for its library directory ($ccProbe -print-libgcc-file-name)"
    }
    $mingwLib = ($libgcc -replace '/lib/gcc/.*$', '/lib')
    $extraLdflags = " -L$mingwLib -Wl,--start-group -lsynchronization -Wl,--end-group"
  }
  return [ordered]@{
    CGO_ENABLED = '1'
    GOOS = $Goos
    GOARCH = $Goarch
    CC = $CC
    PKG_CONFIG_PATH = $PdfiumDir
    CGO_LDFLAGS = $PdfiumRpath + $extraLdflags
  }
}

# Run something with a target's cgo environment in place, then restore the
# variables this process had.
function Invoke-WithEnv([System.Collections.IDictionary]$Vars, [scriptblock]$Body) {
  $saved = @{}
  foreach ($name in $Vars.Keys) {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name)
    Set-Item -Path "env:$name" -Value ([string]$Vars[$name])
  }
  try {
    & $Body
  } finally {
    foreach ($name in $saved.Keys) {
      if ($null -eq $saved[$name]) { Remove-Item -Path "env:$name" -ErrorAction SilentlyContinue }
      else { Set-Item -Path "env:$name" -Value $saved[$name] }
    }
  }
}

function Start-Build {
  param(
    [Parameter(Mandatory)][System.Collections.IDictionary]$Env,
    [Parameter(Mandatory)][string]$Root,
    [Parameter(Mandatory)][string]$Out,
    [Parameter(Mandatory)][string]$Ldflags
  )
  # One bash script, so each assignment stays one value even with spaces, as
  # in the .sh; the values are spliced in as shell-quoted literals because
  # Windows PowerShell drops an empty argument on the way out.
  $buildScript = "set -euo pipefail`ncd " + (ConvertTo-ShellLiteral $Root) + "`n"
  $prefix = ''
  foreach ($name in $Env.Keys) {
    $prefix += "$name=" + (ConvertTo-ShellLiteral ([string]$Env[$name])) + " "
  }
  $buildScript += $prefix + "go build -trimpath -tags fts5 -ldflags " + (ConvertTo-ShellLiteral $Ldflags) +
    " -o " + (ConvertTo-ShellLiteral $Out) + " ./cmd/forebrain`n"
  $file = New-TempTextFile $buildScript
  try {
    & $script:Bash $file
    $code = $LASTEXITCODE
  } finally {
    Remove-Item -LiteralPath $file -Force -ErrorAction SilentlyContinue
  }
  if ($code -ne 0) { exit $code }
}

# SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# NPM_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
# ROOT_DIR="$(cd "$NPM_DIR/.." && pwd)"
$script:NPM_DIR = Resolve-Dir (Join-Path $PSScriptRoot '..')
$script:ROOT_DIR = Resolve-Dir (Join-Path $script:NPM_DIR '..')
$script:RootUnix = To-UnixPath $script:ROOT_DIR
if (-not $script:RootUnix) { Exit-With "could not convert the repository path to a Unix path (cygpath failed)" }

# FOREBRAIN_VERSION="${FOREBRAIN_VERSION:-$(tr -d '[:space:]' < "$ROOT_DIR/VERSION")}"
if ($env:FOREBRAIN_VERSION) {
  $forebrainVersion = $env:FOREBRAIN_VERSION
} elseif ($Version) {
  $forebrainVersion = $Version
} else {
  $forebrainVersion = (Get-Content -LiteralPath (Join-Path $script:ROOT_DIR 'VERSION') -Raw) -replace '\s', ''
}

# DEFAULT_TARGET="$(go env GOOS)/$(go env GOARCH)"
# TARGETS="${FOREBRAIN_BUILD_TARGETS:-$DEFAULT_TARGET}"
$defaultTarget = "$(Get-GoEnv GOOS)/$(Get-GoEnv GOARCH)"
if ($env:FOREBRAIN_BUILD_TARGETS) {
  $targets = $env:FOREBRAIN_BUILD_TARGETS
} elseif ($Targets) {
  $targets = $Targets
} else {
  $targets = $defaultTarget
}

# In-tree subscription plugins are discovered here, so both bridges — the Go
# blank-import file and the frontend plugin registry — are fresh before the web
# UI and the binaries are built, even when the UI rebuild below is skipped.
Invoke-Script 'gen-subscription-plugins.sh'

# The `make ui` recipe, carried out here because make is not part of a Windows
# install: generate the bridges, empty pkg/gateway/dist (keeping .gitkeep), then
# install and build the frontend straight into it.
function Build-Ui {
  Invoke-Script 'gen-subscription-plugins.sh'

  $webuiDist = Join-Path $script:ROOT_DIR 'pkg/gateway/dist'
  if (Test-Path -LiteralPath $webuiDist) {
    Get-ChildItem -LiteralPath $webuiDist -Force |
      Where-Object { $_.Name -ne '.gitkeep' } |
      ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force }
  }

  Push-Location (Join-Path $script:ROOT_DIR 'frontend')
  try {
    $env:CI = 'true'
    & corepack pnpm install --frozen-lockfile
    if ($LASTEXITCODE -ne 0) { throw "corepack pnpm install --frozen-lockfile exited $LASTEXITCODE" }
    & corepack pnpm build
    if ($LASTEXITCODE -ne 0) { throw "corepack pnpm build exited $LASTEXITCODE" }
  } finally {
    Pop-Location
  }
}

if ($env:FOREBRAIN_SKIP_UI_BUILD -eq '1' -or $SkipUiBuild) {
  if (-not (Test-Path -LiteralPath (Join-Path $script:ROOT_DIR 'pkg/gateway/dist/index.html') -PathType Leaf)) {
    Exit-With "pkg/gateway/dist has no web UI build; run make ui first"
  }
} else {
  Write-Out "==> building the web UI (make ui)"
  try {
    Build-Ui
  } catch [System.Management.Automation.RuntimeException] {
    # A native command that fails makes PowerShell itself throw.
    Exit-With "web UI build failed; fix the frontend build, or set FOREBRAIN_SKIP_UI_BUILD=1 to embed the existing pkg/gateway/dist"
  }
  Write-Out "==> web UI rebuilt into pkg/gateway/dist (gitignored; nothing to commit)"
}

# The `make chrome` recipe, carried out here because make is not part of a
# Windows install: install the extension's dev dependencies and bundle
# editors/chrome/dist.
function Build-Chrome {
  Push-Location (Join-Path $script:ROOT_DIR 'editors/chrome')
  try {
    & npm ci --no-audit --no-fund
    if ($LASTEXITCODE -ne 0) { throw "npm ci --no-audit --no-fund exited $LASTEXITCODE" }
    & node build.mjs
    if ($LASTEXITCODE -ne 0) { throw "node build.mjs exited $LASTEXITCODE" }
  } finally {
    Pop-Location
  }
}

# The Chrome extension rides in every platform package: `forebrain browser
# install` copies it into the forebrain home from beside the binary.
# editors/chrome/dist is gitignored, so build it here the same way the web UI
# above is built, unless the caller says the tree already carries one.
if ($env:FOREBRAIN_SKIP_CHROME_BUILD -eq '1' -or $SkipChromeBuild) {
  if (-not (Test-Path -LiteralPath (Join-Path $script:ROOT_DIR 'editors/chrome/dist/manifest.json') -PathType Leaf)) {
    Exit-With "editors/chrome/dist has no manifest.json; run make chrome first"
  }
} else {
  Write-Out "==> building the Chrome extension (make chrome)"
  try {
    Build-Chrome
  } catch [System.Management.Automation.RuntimeException] {
    # A native command that fails makes PowerShell itself throw.
    Exit-With "Chrome extension build failed; fix editors/chrome, or set FOREBRAIN_SKIP_CHROME_BUILD=1 to reuse the existing editors/chrome/dist"
  }
  Write-Out "==> Chrome extension rebuilt into editors/chrome/dist (gitignored; nothing to commit)"
}

# DIST_DIR="$NPM_DIR/dist"; rm -rf "$DIST_DIR"; mkdir -p "$DIST_DIR"
$distDir = Join-Path $script:NPM_DIR 'dist'
if (Test-Path -LiteralPath $distDir) {
  Remove-Item -LiteralPath $distDir -Recurse -Force
}
New-Item -ItemType Directory -Path $distDir -Force | Out-Null

# The CJK fallback fonts are one target-independent set; fetch them once so
# install-assets.sh (per target, below) ships them as the "fonts" asset.
Invoke-Script 'fetch-pdfium-fonts.sh'
# The console font ships with the windows packages alone, so only a run that
# builds one fetches it.
# case " $TARGETS " in *" windows/"*) scripts/fetch-console-fonts.sh ;; esac
if (($targets -split '\s+' | Where-Object { $_ }) -match '^windows/') {
  Invoke-Script 'fetch-console-fonts.sh'
}

function Get-Triple([string]$Target) {
  switch ($Target) {
    'darwin/arm64' { return 'aarch64-apple-darwin' }
    'darwin/amd64' { return 'x86_64-apple-darwin' }
    'linux/amd64' { return 'x86_64-unknown-linux-gnu' }
    'linux/arm64' { return 'aarch64-unknown-linux-gnu' }
    'windows/amd64' { return 'x86_64-pc-windows-gnu' }
    default { return $null }
  }
}

function Get-PkgName([string]$Target) {
  switch ($Target) {
    'darwin/arm64' { return 'forebrain-darwin-arm64' }
    'darwin/amd64' { return 'forebrain-darwin-x64' }
    'linux/amd64' { return 'forebrain-linux-x64' }
    'linux/arm64' { return 'forebrain-linux-arm64' }
    'windows/amd64' { return 'forebrain-win32-x64' }
    default { return $null }
  }
}

function Get-NpmOs([string]$Target) {
  switch ($Target.Substring(0, $Target.IndexOf('/'))) {
    'darwin' { return 'darwin' }
    'linux' { return 'linux' }
    'windows' { return 'win32' }
    default { return $null }
  }
}

function Get-NpmCpu([string]$Target) {
  switch ($Target.Substring($Target.LastIndexOf('/') + 1)) {
    'amd64' { return 'x64' }
    'arm64' { return 'arm64' }
    default { return $null }
  }
}

function Build-Target([string]$Target) {
  $goos = $Target.Substring(0, $Target.IndexOf('/'))
  $goarch = $Target.Substring($Target.LastIndexOf('/') + 1)
  $triple = Get-Triple $Target
  $pkgShort = Get-PkgName $Target
  $pkgDir = Join-Path $distDir "@forebrain-harness/$pkgShort"
  $binDir = Join-Path $pkgDir "vendor/$triple/bin"
  New-Item -ItemType Directory -Path $binDir -Force | Out-Null

  # bin_ext=""; [ "$goos" = "windows" ] && bin_ext=".exe"
  $binExt = ''
  if ($goos -eq 'windows') { $binExt = '.exe' }

  # The release binary is built as `make build` builds it: -trimpath keeps the
  # build machine's paths out of it, and -s -w drop the symbol table and DWARF
  # debug info, which a user never reads (panic stack traces come from the
  # runtime's own tables and survive the strip).
  #
  # CGO is required on every platform (weixin silk voice decoding, sqlite, etc.).
  # When cross-compiling to a foreign OS we must point cgo at the matching C
  # toolchain; the host toolchain only works for native builds.
  $cc = ''
  $hostGoos = Get-GoEnv GOHOSTOS
  $hostGoarch = Get-GoEnv GOHOSTARCH
  if ($goos -ne $hostGoos -or $goarch -ne $hostGoarch) {
    switch ($Target) {
      'windows/amd64' { $cc = if ($env:FOREBRAIN_CC_WINDOWS_AMD64) { $env:FOREBRAIN_CC_WINDOWS_AMD64 } else { 'x86_64-w64-mingw32-gcc' } }
      'linux/amd64' { $cc = if ($env:FOREBRAIN_CC_LINUX_AMD64) { $env:FOREBRAIN_CC_LINUX_AMD64 } else { '' } }
      'linux/arm64' { $cc = if ($env:FOREBRAIN_CC_LINUX_ARM64) { $env:FOREBRAIN_CC_LINUX_ARM64 } else { 'aarch64-linux-gnu-gcc' } }
      'darwin/arm64' { $cc = if ($env:FOREBRAIN_CC_DARWIN_ARM64) { $env:FOREBRAIN_CC_DARWIN_ARM64 } else { '' } }
      'darwin/amd64' { $cc = if ($env:FOREBRAIN_CC_DARWIN_AMD64) { $env:FOREBRAIN_CC_DARWIN_AMD64 } else { '' } }
    }
  }

  Write-Out "==> building $Target ($triple)"
  Invoke-Script 'fetch-libtokenizers.sh' @($Target)
  # PDFium links through `// #cgo pkg-config: pdfium`, so the build needs the
  # target's pdfium.pc on PKG_CONFIG_PATH. The shared library also ships beside
  # the binary; an rpath that reaches the binary's own directory makes the
  # package work wherever it is unpacked.
  Invoke-Script 'fetch-pdfium.sh' @($Target)
  $pdfiumDir = Join-Path $script:ROOT_DIR "third_party/pdfium/${goos}_${goarch}"
  $pdfiumDirUnix = To-UnixPath $pdfiumDir
  if (-not $pdfiumDirUnix) { Exit-With "could not convert $pdfiumDir to a Unix path (cygpath failed)" }
  $pdfiumRpath = ''
  $pdfiumLibGlob = ''
  switch ($goos) {
    'darwin' { $pdfiumRpath = '-Wl,-rpath,@loader_path'; $pdfiumLibGlob = 'libpdfium.dylib' }
    'linux' { $pdfiumRpath = '-Wl,-rpath,$ORIGIN'; $pdfiumLibGlob = 'libpdfium.so' }
    'windows' { $pdfiumLibGlob = 'pdfium.dll' }
  }

  $ldflags = "-s -w -X github.com/forebrain-harness/forebrain-harness/pkg/home.Version=v$forebrainVersion"
  $cgoEnv = Get-CgoEnvironment -PdfiumDir $pdfiumDirUnix -PdfiumRpath $pdfiumRpath -Goos $goos -Goarch $goarch -CC $cc
  Start-Build -Env $cgoEnv -Root $script:RootUnix -Out (Join-Path $pkgDir "vendor/$triple/bin/forebrain$binExt") -Ldflags $ldflags

  # chmod +x ... || true: NTFS has no executable bit, so there is nothing to set.
  # The PDFium shared library rides beside the binary (darwin/linux in lib/,
  # windows in bin/), which is where the rpath above — or the Windows loader —
  # looks for it.
  $pdfiumSrc = Join-Path $pdfiumDir "lib/$pdfiumLibGlob"
  if ($goos -eq 'windows') { $pdfiumSrc = Join-Path $pdfiumDir "bin/$pdfiumLibGlob" }
  Copy-Item -LiteralPath $pdfiumSrc -Destination $binDir -Force
  # The dictionary, the model catalog and the CJK fonts ship in the same package
  # as the binary, so one install puts them all where forebrain reads them. The
  # target is named so the console font rides with the windows package alone.
  Invoke-WithEnv $cgoEnv {
    Invoke-Script 'install-dictionary.sh' @($binDir)
    Invoke-Script 'install-assets.sh' @($binDir, $goos)
  }
  # The Chrome extension rides in the same package: `forebrain browser install`
  # copies it into the forebrain home from beside the binary when --from is not
  # given. It is platform independent and built once above.
  $extDir = Join-Path $script:ROOT_DIR 'editors/chrome/dist'
  if (-not (Test-Path -LiteralPath (Join-Path $extDir 'manifest.json') -PathType Leaf)) {
    Exit-With 'build-platform-packages: editors/chrome/dist has no manifest.json — run `make chrome` first'
  }
  $extDest = Join-Path $binDir 'browser-extension'
  New-Item -ItemType Directory -Path $extDest -Force | Out-Null
  Get-ChildItem -LiteralPath $extDir -Force | ForEach-Object {
    Copy-Item -LiteralPath $_.FullName -Destination $extDest -Recurse -Force
  }
  # A package that cannot search memory is a package to reject here, not a
  # failure for the user to discover later. The dictionaries ship beside the
  # binary (above); the runtime seeds them into the forebrain home on first
  # need, which is what makes every later binary sharing that home search.
  # The tool is built from this tree, so it links libtokenizers and PDFium the
  # same way the binary does: under the target's cgo environment.
  $verifyEnv = Get-CgoEnvironment -PdfiumDir $pdfiumDirUnix -PdfiumRpath $pdfiumRpath -Goos $hostGoos -Goarch $hostGoarch
  Invoke-WithEnv $verifyEnv {
    Push-Location $script:ROOT_DIR
    try {
      & go run ./cmd/installdict -verify $binDir
      if ($LASTEXITCODE -ne 0) { throw "installdict -verify exited $LASTEXITCODE" }
    } finally {
      Pop-Location
    }
  }

  # cat > "$pkg_dir/package.json" <<JSON ... JSON: written verbatim, LF only.
  $packageJson = "{
  `"name`": `"@forebrain-harness/$pkgShort`",
  `"version`": `"$forebrainVersion`",
  `"description`": `"forebrain native binary for $Target`",
  `"license`": `"Apache-2.0`",
  `"os`": [`"$(Get-NpmOs $Target)`"],
  `"cpu`": [`"$(Get-NpmCpu $Target)`"],
  `"files`": [`"vendor/`"],
  `"repository`": {
    `"type`": `"git`",
    `"url`": `"https://github.com/forebrain-harness/forebrain-harness.git`"
  }
}
"
  $packageFile = New-TempTextFile $packageJson
  try {
    Move-Item -LiteralPath $packageFile -Destination (Join-Path $pkgDir 'package.json') -Force
  } finally {
    Remove-Item -LiteralPath $packageFile -Force -ErrorAction SilentlyContinue
  }
}

# The model catalog is regenerated from the local models.dev snapshot when the
# developer has one (assets/catalog.json, gitignored): that snapshot is the only
# refresh path there is, and a package build is the moment the shipped data has
# to match it. A checkout without the snapshot — CI and the release matrix —
# skips the step and ships the committed assets/models.json unchanged.
if (Test-Path -LiteralPath (Join-Path $script:ROOT_DIR 'assets/catalog.json') -PathType Leaf) {
  Write-Out "==> regenerating the model catalog from assets/catalog.json"
  $catalog = Join-Path $script:ROOT_DIR 'assets/catalog.json'
  try {
    Invoke-Script 'merge-catalog-into-models.sh' @($catalog)
  } catch [System.Management.Automation.RuntimeException] {
    Exit-With "model catalog regeneration failed; fix the snapshot, or remove assets/catalog.json to ship the committed models.json"
  }
} else {
  Write-Out "==> no models.dev snapshot (assets/catalog.json); shipping the committed assets/models.json"
}

foreach ($target in ($targets -split '\s+' | Where-Object { $_ })) {
  Build-Target $target
}

# The Chrome extension built above is installed into this machine's forebrain
# home from the host platform's freshly built binary: `browser install
# --no-open` refreshes <home>/browser-extension, the host link and the
# native-messaging manifests, leaving the browser loading what this checkout
# built (the extension's copy beside the binary is the one in the package).
if ($env:FOREBRAIN_SKIP_BROWSER_EXT -eq '1' -or $SkipBrowserExt) {
  Write-Out "==> leaving the browser extension alone (FOREBRAIN_SKIP_BROWSER_EXT=1)"
} else {
  $hostGoos = Get-GoEnv GOHOSTOS
  $hostGoarch = Get-GoEnv GOHOSTARCH
  $browserHostTarget = "$hostGoos/$hostGoarch"
  $browserHostPkg = Get-PkgName $browserHostTarget
  $browserHostTriple = Get-Triple $browserHostTarget
  $browserHostBin = Join-Path $distDir "@forebrain-harness/$browserHostPkg/vendor/$browserHostTriple/bin/forebrain"
  if ($hostGoos -eq 'windows') { $browserHostBin = "$browserHostBin.exe" }
  if (-not (Test-Path -LiteralPath $browserHostBin -PathType Leaf)) {
    Exit-With "==> no $browserHostTarget binary was produced ($browserHostBin): name this platform in FOREBRAIN_BUILD_TARGETS"
  }
  Write-Out "==> installing the Chrome extension into the forebrain home"
  & $browserHostBin browser install --no-open | Out-Host
  if ($LASTEXITCODE -ne 0) { Exit-With "==> forebrain browser install exited $LASTEXITCODE" }
}

# The extension is packaged by its own script (it owns the webview build, the
# host/webview gates and the vendor staging), never by a second copy of that
# logic here: it turns the packages built above into one VSIX per platform, each
# carrying its own binary. The host platform's VSIX then goes into this
# machine's VS Code, and the run checks that what landed is that platform
# package — a version match alone would also accept the small dev VSIX, which
# runs whatever `forebrain` is on PATH.
if ($env:FOREBRAIN_SKIP_VSCODE_EXT -eq '1' -or $SkipVscodeExt) {
  Write-Out "==> leaving the VS Code extension alone (FOREBRAIN_SKIP_VSCODE_EXT=1)"
} else {
  Write-Out "==> packaging the VS Code extension per platform"
  try {
    Invoke-Script 'build-vscode-release-ext.sh' @('--from', $distDir)
  } catch [System.Management.Automation.RuntimeException] {
    # build-vscode-release-ext.sh already said why on stderr; end the run here.
    exit 1
  }
  # node resolves the path itself, so it is handed the Windows spelling: a
  # MSYS path like /e/... is not a file to a native node.exe.
  $vscodePkgJson = (Join-Path $script:ROOT_DIR 'editors/vscode/package.json') -replace '\\', '/'
  $extVersion = (& node -p "require('$vscodePkgJson').version" | Out-String).Trim()
  if ($LASTEXITCODE -ne 0) { Exit-With "could not read editors/vscode/package.json" }
  $hostTarget = (& node -p "process.platform + '-' + process.arch" | Out-String).Trim()
  if ($LASTEXITCODE -ne 0) { Exit-With "could not read node's platform" }
  $vsix = Join-Path $script:ROOT_DIR "editors/vscode/out/forebrain-vscode-$extVersion-$hostTarget.vsix"
  if (-not (Test-Path -LiteralPath $vsix -PathType Leaf)) {
    Exit-With "==> no $hostTarget VSIX was produced ($vsix): name this platform in FOREBRAIN_BUILD_TARGETS"
  }
  # The CLI on Windows is `code.cmd` (a batch shim), which is an ExternalScript,
  # not an Application; either counts, as `command -v code` counts both.
  $code = Get-Command code -CommandType Application, ExternalScript -ErrorAction SilentlyContinue | Select-Object -First 1
  if (-not $code) {
    Exit-With "==> no VS Code CLI on PATH, so nothing could be installed; set FOREBRAIN_SKIP_VSCODE_EXT=1 to mean that on purpose"
  }
  Write-Out "==> installing $vsix into VS Code"
  & code --install-extension $vsix --force | Out-Host
  if ($LASTEXITCODE -ne 0) { Exit-With "==> VS Code refused to install $vsix" }
  $listed = & code --list-extensions --show-versions | Where-Object { $_ -ieq "forebrain.forebrain-vscode@$extVersion" }
  if (-not $listed) {
    Exit-With "==> VS Code does not list forebrain.forebrain-vscode@$extVersion after installing it"
  }
  if ($env:VSCODE_EXTENSIONS_DIR) { $extRoot = $env:VSCODE_EXTENSIONS_DIR } else { $extRoot = Join-Path $HOME '.vscode/extensions' }
  $extDir = Join-Path $extRoot "forebrain.forebrain-vscode-$extVersion"
  if (Test-Path -LiteralPath $extDir -PathType Container) {
    # ls -d "$EXT_DIR"/vendor/*/bin/forebrain* | head -1
    $vendorBin = $null
    $vendorRoot = Join-Path $extDir 'vendor'
    if (Test-Path -LiteralPath $vendorRoot -PathType Container) {
      foreach ($vendorTriple in (Get-ChildItem -LiteralPath $vendorRoot -Directory)) {
        $vendorTripleBin = Join-Path $vendorTriple.FullName 'bin'
        if (-not (Test-Path -LiteralPath $vendorTripleBin -PathType Container)) { continue }
        foreach ($candidate in (Get-ChildItem -LiteralPath $vendorTripleBin -Filter 'forebrain*' -File)) {
          # forebrain and forebrain.exe only, which is what the shell glob names.
          if ($candidate.Name -match '^forebrain(\.exe)?$') { $vendorBin = $candidate; break }
        }
        if ($vendorBin) { break }
      }
    }
    if (-not $vendorBin) {
      Exit-With "==> $extDir carries no vendor/ binary: an older package is still installed"
    }
    $vendorRel = $vendorBin.FullName.Substring($extDir.Length + 1) -replace '\\', '/'
    Write-Out "==> installed: forebrain.forebrain-vscode@$extVersion, running $vendorRel (reload the window to pick it up)"
  } else {
    Write-Out "==> installed: forebrain.forebrain-vscode@$extVersion (reload the window to pick it up); vendor/ not checked: no $extDir here"
  }
}

Write-Out "==> done. packages under $distDir"
$harness = Join-Path $distDir '@forebrain-harness'
if (Test-Path -LiteralPath $harness -PathType Container) {
  Get-ChildItem -LiteralPath $harness | ForEach-Object { Write-Out $_.Name }
}