<#
.SYNOPSIS
Собирает клиент и сервер GophKeeper и записывает в них версию, дату сборки и коммит.

.DESCRIPTION
Программы для этой системы попадают в каталог bin. С ключом -All скрипт собирает
их для Windows, Linux и macOS в каталог dist, как make release.

.PARAMETER Version
Версия. По умолчанию её определяет git: по тегу, а если тегов нет — по коммиту.

.PARAMETER All
Собрать программы для всех поддерживаемых систем.

.EXAMPLE
./scripts/build.ps1

.EXAMPLE
./scripts/build.ps1 -Version v1.0.0 -All
#>
[CmdletBinding()]
param(
    [string]$Version,
    [switch]$All
)

$ErrorActionPreference = 'Stop'

$platforms = @(
    'windows/amd64', 'windows/arm64',
    'linux/amd64', 'linux/arm64',
    'darwin/amd64', 'darwin/arm64'
)

function Build-Programs([string]$Directory) {
    $flags = "-s -w -X main.buildVersion=$Version -X main.buildDate=$date -X main.buildCommit=$commit"
    go build -trimpath -ldflags $flags -o "$Directory/" ./cmd/...
    if ($LASTEXITCODE -ne 0) {
        throw "Не удалось собрать программы: $Directory"
    }

    Write-Output "Готово: $Directory"
}

$saved = @{ CGO_ENABLED = $env:CGO_ENABLED; GOOS = $env:GOOS; GOARCH = $env:GOARCH }
Push-Location (Split-Path $PSScriptRoot)

try {
    if (-not $Version) {
        $Version = git describe --tags --always --dirty
    }

    $commit = git rev-parse --short HEAD
    $date = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ', [cultureinfo]::InvariantCulture)

    if ($All) {
        $env:CGO_ENABLED = '0'

        foreach ($platform in $platforms) {
            $env:GOOS, $env:GOARCH = $platform.Split('/')
            Build-Programs "dist/$($platform.Replace('/', '-'))"
        }
    }
    else {
        Build-Programs 'bin'
    }
}
finally {
    # Скрипт работает в сеансе пользователя, поэтому возвращает всё, что изменил.
    Pop-Location
    foreach ($name in $saved.Keys) {
        if ($null -eq $saved[$name]) {
            Remove-Item "Env:$name" -ErrorAction Ignore
        }
        else {
            Set-Item "Env:$name" $saved[$name]
        }
    }
}
