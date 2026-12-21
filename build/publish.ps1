# Builds the goapp image, tags it with the next 0.1.x version and pushes it to
# Docker Hub. VERSION holds the last published version and is only updated after
# a successful push. Requires a running Docker and a prior "docker login".
$ErrorActionPreference = 'Stop'

$image = 'zorotonet/simple-web-go'
$root = Split-Path -Parent $PSScriptRoot
$versionFile = Join-Path $PSScriptRoot 'VERSION'

if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
    throw 'docker was not found on PATH. Install and start Docker first.'
}

$last = (Get-Content $versionFile -Raw).Trim()
if ($last -notmatch '^0\.1\.(\d+)$') {
    throw "VERSION must look like 0.1.x, got '$last'"
}
$patch = [int]$Matches[1] + 1

# Skip versions already on Docker Hub, e.g. pushed from another machine.
# A missing tag is reported on stderr, which must not stop the script.
while ($true) {
    $ErrorActionPreference = 'Continue'
    docker manifest inspect "${image}:0.1.$patch" 2>&1 | Out-Null
    $exists = $LASTEXITCODE -eq 0
    $ErrorActionPreference = 'Stop'
    if (-not $exists) { break }
    $patch++
}

$version = "0.1.$patch"
$tag = "${image}:$version"

Write-Host "Building $tag"
docker build -f (Join-Path $PSScriptRoot 'Dockerfile') -t $tag (Join-Path $root 'goapp')
if ($LASTEXITCODE -ne 0) { throw 'docker build failed' }

Write-Host "Pushing $tag"
docker push $tag
if ($LASTEXITCODE -ne 0) { throw 'docker push failed (are you logged in as zorotonet?)' }

Set-Content -Path $versionFile -Value $version -Encoding ascii
Write-Host "Published $tag"
