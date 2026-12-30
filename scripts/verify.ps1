# Runs the project on this computer and writes down what happened.
#
#   powershell -ExecutionPolicy Bypass -File scripts\verify.ps1
#
# Needs Go 1.24 or later. Installs nothing, listens only on 127.0.0.1 and writes
# only under .ackfork. Made for Windows PowerShell 5.1 and later.

$ErrorActionPreference = 'Continue'
$env:GOTOOLCHAIN = 'local' # never download another Go
Remove-Item Env:ACKFORK_TARGET -ErrorAction SilentlyContinue
Set-Location (Split-Path -Parent $PSScriptRoot)
New-Item -ItemType Directory -Force .ackfork | Out-Null
$dir = Join-Path (Get-Location) '.ackfork'
$report = Join-Path $dir 'verify.txt'
$bin = Join-Path $dir 'verify-ackfork.exe'
$history = Join-Path $dir 'verify-history.jsonl'
$sweep = Join-Path $dir 'verify-sweep.jsonl'
$served = Join-Path $dir 'verify-serve.txt'
$case = Join-Path $dir 'verify-case.json'
$sealed = Join-Path $dir 'verify-sealed.json'
$script:failed = 0

function Note($text) {
    Write-Host $text
    Add-Content -Path $report -Value $text -Encoding UTF8
}

function Stop-Here($why) {
    Note "STOPPED  $why"
    exit 1
}

# Runs one program. It must start, exit with $want, print $says and not print $never.
function Check($name, $want, $says, [scriptblock]$command, $never = '\[build failed\]|\[setup failed\]|target did not build') {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $global:LASTEXITCODE = $null # stays null if the program never started
    $out = @(& $command 2>&1 | ForEach-Object { "$_" })
    $code = $global:LASTEXITCODE
    $text = $out -join "`n"
    $why = ''
    if ($null -eq $code) { $why = 'did not run' }
    elseif ($code -ne $want) { $why = "exit $code, wanted $want" }
    elseif ($text -match $never) { $why = 'exit code is right, but something did not compile' }
    elseif ($text -notmatch $says) { $why = "exit code is right, but the output lacks: $says" }
    $took = '{0:n1} s' -f $clock.Elapsed.TotalSeconds
    if (-not $why) { Note "ok    $name  ($took)"; return $true }
    $script:failed++
    Note "FAIL  $name  ($took): $why"
    $out | Select-Object -Last 30 | ForEach-Object { Note "        $_" }
    return $false
}

Set-Content -Path $report -Value 'AckFork check' -Encoding UTF8
Note (Get-Date -Format 'yyyy-MM-dd HH:mm')
Note ([Environment]::OSVersion.VersionString)
if ($env:OS -ne 'Windows_NT') { Note 'This is not Windows, so the result says nothing about Windows.' }

if (-not (Get-Command go -CommandType Application -ErrorAction SilentlyContinue)) { Stop-Here 'Go is not on the PATH. Install Go 1.24 or later from https://go.dev/dl and open a new terminal.' }
$version = ''
try { $version = "$(go version 2>&1)" } catch { $version = "$_" }
Note $version
if ($version -notmatch 'go(\d+)\.(\d+)') { Stop-Here 'Go is on the PATH but does not run.' }
if ([int]$Matches[1] -eq 1 -and [int]$Matches[2] -lt 24) { Stop-Here 'Go 1.24 or later is needed.' }

# Nothing from an earlier run may stand in for this one.
$old = @($bin, $history, $sweep, $served, $case, $sealed) + @(Get-ChildItem builds -Directory | ForEach-Object { Join-Path $dir "bin/$($_.Name)"; Join-Path $dir "bin/$($_.Name).exe" })
$old | Where-Object { Test-Path $_ } | Remove-Item -Force -ErrorAction SilentlyContinue
$left = @($old | Where-Object { Test-Path $_ })
if ($left) { Stop-Here "Files from an earlier run cannot be removed. Is AckFork still running? $($left -join ', ')" }

$null = Check 'go vet' 0 '' { go vet ./... }
$null = Check 'go test' 0 'ok\s+ackfork/storage' { go test -count=1 ./... }
if (-not (Check 'compile the program' 0 '' { go build -o $bin ./cmd/ackfork })) { Stop-Here 'Nothing else can run.' }
if (-not (Check 'compile the example services' 0 'safe\s.*sha256' { & $bin build })) { Stop-Here 'Nothing else can run.' }
$null = Check 'review the last seat' 0 'decision\s+fixed-on-this-case' { & $bin review last-seat }
$null = Check 'save a reduced case' 0 'decision\s+fixed-on-this-case' { & $bin review last-seat -reduce -case $case }
$null = Check 'seal it with its source and builds' 0 'sealed' { & $bin seal $case -out $sealed }
$null = Check 'replay, reduce and rebuild it' 0 'rebuild\s+agreed' { & $bin verify -replay -rebuild $sealed }
$null = Check 'sweep 140 schedules' 0 'ran 140, resumed 0' { & $bin sweep -seeds 10 -out $sweep }

# PowerShell writes this file in its own encoding, which is the point.
$null = Check 'write a history with >' 0 '' { go run ./examples/seatservice -bug > $history }
$null = Check 'audit finds the double booking' 1 'breaks\s+\[double-confirmation\]' { & $bin audit $history }

$env:ACKFORK_TARGET = 'safe'
$null = Check 'exported test passes on the fix' 0 'ok\s+ackfork/regress/cases/last-seat' { go test -count=1 ./regress/cases/last-seat }
$env:ACKFORK_TARGET = 'early'
$null = Check 'exported test fails on the bug, for the right reason' 1 'ACKFORK full case: contract violated \[double-confirmation\]' { go test -count=1 ./regress/cases/last-seat }
Remove-Item Env:ACKFORK_TARGET

# Port 0 asks for a free one, so an older server cannot answer instead.
$page, $server = '', $null
try { $server = Start-Process -FilePath $bin -ArgumentList 'serve', '-addr', '127.0.0.1:0' -RedirectStandardOutput $served -PassThru -ErrorAction Stop } catch { Note "        $_" }
if ($server) {
    foreach ($i in 1..40) {
        Start-Sleep -Milliseconds 250
        if ("$(Get-Content $served -Raw -ErrorAction SilentlyContinue)" -match 'http://127\.0\.0\.1:\d+') {
            try { $page = (Invoke-WebRequest -UseBasicParsing $Matches[0]).Content; break } catch { }
        }
    }
    Stop-Process -Id $server.Id -ErrorAction SilentlyContinue
}
if ($page -match 'name="ackfork-engine" content="local"') { Note 'ok    the workbench is served' } else { $script:failed++; Note 'FAIL  the workbench is served: no page from the program just built' }

if ($script:failed) { Note "$($script:failed) failed" } else { Note 'All passed' }
Write-Host "Written to $report"
exit [int]($script:failed -gt 0)
