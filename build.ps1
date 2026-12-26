$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
$env:CGO_ENABLED='0'
$env:GOARCH='amd64'
$env:GOOS='linux'
go build -trimpath -buildvcs=false -ldflags="-s -w" -o deploy/zrweb-linux-amd64 .
if ($LASTEXITCODE) { throw "Linux build failed" }
$hash=(Get-FileHash deploy/zrweb-linux-amd64 -Algorithm SHA256).Hash.ToLower()
[IO.File]::WriteAllText("$PSScriptRoot/deploy/SHA256SUMS", "$hash  zrweb-linux-amd64`n")
$env:GOOS='windows'
go build -trimpath -buildvcs=false -ldflags="-s -w" -o dist/zrweb-preview.exe .
if ($LASTEXITCODE) { throw "Preview build failed" }
