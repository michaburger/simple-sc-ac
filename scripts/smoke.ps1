# Smoke test of the binaries: builds them, starts simple-sc and simple-ac in a temporary
# folder, and sends three uplinks with sim-bs. Passes when the uplinks reach simple-ac.
# Uses the default ports 16107, 17107, 8107 and 8108. See docs/testing.md.
Set-Location (Join-Path $PSScriptRoot '..')
go build -o bin/ ./cmd/...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
$dir = Join-Path ([IO.Path]::GetTempPath()) ("smoke-" + [guid]::NewGuid())
New-Item -ItemType Directory $dir | Out-Null
$ep = '02-00-00-00-00-00-00-01'
$key = '000102030405060708090A0B0C0D0E0F' # generated, not a device key
$procs = @()

# Wait-Until retries a check for up to 10 seconds.
function Wait-Until($what, $check) {
    for ($i = 0; $i -lt 40; $i++) {
        try { if (& $check) { return } } catch {}
        Start-Sleep -Milliseconds 250
    }
    throw "smoke test failed: $what"
}

# Invoke-Program runs a program with SSCAC_DATA_DIR set, its log goes to setup.log.
function Invoke-Program($data, $program) {
    $env:SSCAC_DATA_DIR = $data
    $out = & $program @args 2>> "$dir/setup.log"
    $code = $LASTEXITCODE
    Remove-Item Env:SSCAC_DATA_DIR
    if ($code -ne 0) { throw "smoke test failed: $program $args" }
    return $out
}

try {
    # the lab shortcut of docs/application-center.md
    $eui = ((Invoke-Program "$dir/ac" .\bin\simple-ac.exe sc list | Select-Object -First 1) -split ' +')[-1]
    Invoke-Program "$dir/sc" .\bin\simple-sc.exe ac add -eui $eui -address 127.0.0.1:17107 -sc-name lab -out "$dir/bundle.json" | Out-Null
    Invoke-Program "$dir/ac" .\bin\simple-ac.exe sc add "$dir/bundle.json" | Out-Null

    $env:SSCAC_DATA_DIR = "$dir/sc"
    $env:SSCAC_BSSCI_UNKNOWN_BASE_STATIONS = 'accept'
    $procs += Start-Process .\bin\simple-sc.exe -PassThru -NoNewWindow -RedirectStandardOutput "$dir/sc.log" -RedirectStandardError "$dir/sc.err.log"
    Remove-Item Env:SSCAC_BSSCI_UNKNOWN_BASE_STATIONS
    $env:SSCAC_DATA_DIR = "$dir/ac"
    $procs += Start-Process .\bin\simple-ac.exe -PassThru -NoNewWindow -RedirectStandardOutput "$dir/ac.log" -RedirectStandardError "$dir/ac.err.log"
    Remove-Item Env:SSCAC_DATA_DIR

    Wait-Until 'simple-ac did not connect' { Invoke-RestMethod http://localhost:8108/api/servicecenters | Where-Object { $_.connected } }
    Invoke-RestMethod -Method Post http://localhost:8108/api/endpoints -Body "{`"epEui`":`"$ep`",`"nwkKey`":`"$key`"}" -ErrorAction Stop | Out-Null
    Wait-Until 'end-point not registered' { (Invoke-RestMethod http://localhost:8107/api/endpoints/$ep).state -eq 'registered' }
    .\bin\sim-bs.exe -data "$dir/sc" -ep "${ep}:$key" -uplinks 3
    if ($LASTEXITCODE -ne 0) { throw 'smoke test failed: sim-bs' }
    Wait-Until 'uplinks did not reach simple-ac' { (Invoke-RestMethod 'http://localhost:8108/api/uplinks?limit=1')[0].packetCnt -eq 3 }
    Write-Output 'smoke test passed: 3 uplinks from sim-bs reached simple-ac'
}
catch {
    Write-Output $_.Exception.Message
    Get-ChildItem "$dir/*.log" | ForEach-Object { Write-Output "== $($_.Name)"; Get-Content $_ -Tail 20 }
    $failed = $true
}
finally {
    $procs | Stop-Process -ErrorAction SilentlyContinue
    $procs | Wait-Process -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $dir -ErrorAction SilentlyContinue
}
if ($failed) { exit 1 }
