# One-line installer untuk otak di Windows (PowerShell).
# Pakai:
#   irm https://raw.githubusercontent.com/teguh-santoso/otak/main/install.ps1 | iex

$ErrorActionPreference = "Stop"

$Repo = "teguh-santoso/otak"
$InstallDir = if ($env:OTAK_INSTALL_DIR) { $env:OTAK_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "otak\bin" }
$Arch = if ([Environment]::Is64BitOperatingSystem) {
    if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
} else {
    throw "Windows 32-bit belum didukung."
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$Dest = Join-Path $InstallDir "otak.exe"
$Asset = "otak-windows-$Arch.exe"
$Ver = if ($env:OTAK_VERSION) { $env:OTAK_VERSION } else { "latest" }
$Url = if ($Ver -eq "latest") {
    "https://github.com/$Repo/releases/latest/download/$Asset"
} else {
    "https://github.com/$Repo/releases/download/$Ver/$Asset"
}

$Downloaded = $false
try {
    Write-Host "Mencoba mengunduh binary siap pakai ($Asset)..."
    Invoke-WebRequest -Uri $Url -OutFile $Dest -UseBasicParsing
    $Downloaded = $true
} catch {
    Write-Host "Binary rilis belum tersedia — mencoba build dari source dengan Go..."
}

if (-not $Downloaded) {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        throw "Go belum terpasang. Pasang Go dari https://go.dev/dl/ lalu jalankan ulang perintah ini."
    }
    if (-not (Get-Command git -ErrorAction SilentlyContinue)) {
        throw "git belum terpasang. Pasang git dari https://git-scm.com/ lalu jalankan ulang perintah ini."
    }
    $Tmp = Join-Path $env:TEMP ("otak-build-" + [Guid]::NewGuid().ToString("N"))
    git clone --depth 1 "https://github.com/$Repo.git" $Tmp
    Push-Location $Tmp
    try {
        go build -trimpath -ldflags "-s -w" -o $Dest ./cmd/otak
    } finally {
        Pop-Location
        Remove-Item -Recurse -Force $Tmp -ErrorAction SilentlyContinue
    }
}

$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($UserPath -notlike "*$InstallDir*") {
    [Environment]::SetEnvironmentVariable("Path", "$UserPath;$InstallDir", "User")
    $env:Path = "$env:Path;$InstallDir"
}

Write-Host ""
Write-Host "Berhasil! otak terpasang di: $Dest"
& $Dest version
Write-Host ""
Write-Host "Langkah selanjutnya (buka ulang terminal bila perlu):"
Write-Host "  1. Siapkan vault & hubungkan ke AI (mis. Hermes):  otak setup hermes"
Write-Host "  2. Buka aplikasi catatan di browser:               otak ui"
