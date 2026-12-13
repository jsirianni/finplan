# Run on Windows PowerShell or pwsh. The profile's final field is an exact
# execution count. Checking that field avoids rounding 99.99% to 100.0%.
$ErrorActionPreference = 'Stop'
$previous = $env:CGO_ENABLED
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CGO_ENABLED = '0'
    go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'go vet failed' }

    go test -count=1 -covermode=atomic '-coverprofile=coverage.out' ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go tests failed' }

    $blocks = @(Get-Content -LiteralPath coverage.out | Select-Object -Skip 1)
    if ($blocks.Count -eq 0) { throw 'Missing coverage records' }
    $missed = @($blocks | Where-Object { $_ -match ' [1-9][0-9]* 0$' })
    if ($missed.Count -gt 0) {
        $missed | Write-Output
        throw 'Some Go statements were never executed'
    }
    Write-Output "All Go statements covered ($($blocks.Count) blocks)."
} finally {
    Pop-Location
    $env:CGO_ENABLED = $previous
}
