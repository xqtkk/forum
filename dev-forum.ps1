# Dev mode with live reload.
# - templates/ and static/ are read from disk: edits show up in the browser at once.
# - When a new build appears as forum-next.exe, the server is restarted on it.
# Stop with Ctrl+C.
$ErrorActionPreference = 'Stop'
$projectDir = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location -LiteralPath $projectDir

$env:FORUM_DEV = '1'
$env:FORUM_HTTP = '1'
$env:PUBLIC_BASE_URL = 'http://localhost:4000'
$env:FORUM_DEV_MAIL = '1'

$app = Join-Path $projectDir 'forum.exe'
$next = Join-Path $projectDir 'forum-next.exe'
$proc = $null
$opened = $false

function Stop-Forum {
    if ($script:proc -and -not $script:proc.HasExited) {
        Stop-Process -Id $script:proc.Id -Force -ErrorAction SilentlyContinue
        $script:proc.WaitForExit(5000) | Out-Null
    }
    $script:proc = $null
}

try {
    while ($true) {
        if (Test-Path -LiteralPath $next) {
            Write-Host "[dev] new build found, restarting..." -ForegroundColor Cyan
            Stop-Forum
            Start-Sleep -Milliseconds 300
            Move-Item -LiteralPath $next -Destination $app -Force
        }
        if (-not $proc -or $proc.HasExited) {
            if ($proc -and $proc.HasExited) {
                Write-Host "[dev] server exited (code $($proc.ExitCode)), restarting in 2s" -ForegroundColor Yellow
                Start-Sleep -Seconds 2
            }
            $proc = Start-Process -FilePath $app -WorkingDirectory $projectDir -NoNewWindow -PassThru
            Write-Host "[dev] forum running on http://localhost:4000 (pid $($proc.Id))" -ForegroundColor Green
            if (-not $opened) {
                Start-Sleep -Seconds 1
                Start-Process 'http://localhost:4000'
                $opened = $true
            }
        }
        Start-Sleep -Milliseconds 700
    }
}
finally {
    Stop-Forum
}
