# Quick check before every commit: formatting, go.mod, vet and all tests.
# See docs/testing.md.
Set-Location (Join-Path $PSScriptRoot '..')
$unformatted = gofmt -l .
if ($unformatted) {
    Write-Output 'gofmt: these files need formatting:'
    Write-Output $unformatted
    exit 1
}
go mod tidy -diff
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
go vet ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
go test @args ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
Write-Output 'check passed'
