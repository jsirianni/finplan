# Run on Windows PowerShell or pwsh. The profile's final field is an exact
# execution count. Checking that field avoids rounding 99.99% to 100.0%.
$ErrorActionPreference = 'Stop'
$previous = $env:CGO_ENABLED
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CGO_ENABLED = '0'
    go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'go vet failed' }

    # The shared PostgreSQL fixture is test-only. Measure every package in the binary.
    $packages = @(go list -deps -f '{{if .Module}}{{if .Module.Main}}{{.ImportPath}}{{end}}{{end}}' ./cmd/finplan)
    if ($LASTEXITCODE -ne 0 -or $packages.Count -eq 0) { throw 'Cannot list application packages' }
    if (-not $env:FINPLAN_TEST_POSTGRES_URL) {
        throw 'Strict coverage needs a disposable PostgreSQL server. See DATABASE.md, or use go test ./... for SQLite alone.'
    }
    go test -count=1 -covermode=atomic '-coverprofile=coverage.out' @packages
    if ($LASTEXITCODE -ne 0) { throw 'Go tests failed' }

    $blocks = @(Get-Content -LiteralPath coverage.out | Select-Object -Skip 1)
    foreach ($pkg in $packages) {
        if (-not ($blocks -cmatch "^$([regex]::Escape($pkg))/[^/]+\.go:\S+ [1-9][0-9]* [0-9]+$")) {
            throw "Missing coverage records for $pkg"
        }
    }
    $missed = @($blocks | Where-Object { $_ -match ' [1-9][0-9]* 0$' })
    if ($missed.Count -gt 0) {
        $missed | Write-Output
        throw 'Some Go statements were never executed'
    }
    Write-Output "All application statements covered ($($blocks.Count) blocks)."
} finally {
    Pop-Location
    $env:CGO_ENABLED = $previous
}
