$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot '..\scripts\build-stamp.ps1')

$cases = @(
    @{ Utc = '2026-12-06T15:59:59Z'; Want = '20261206-local' }
    @{ Utc = '2026-12-06T16:29:59Z'; Want = '20261207-local' }
    @{ Utc = '2026-12-07T03:04:05Z'; Want = '20261207-local' }
)

foreach ($case in $cases) {
    $now = [DateTimeOffset]::Parse($case.Utc, [Globalization.CultureInfo]::InvariantCulture)
    $actual = New-BeijingBuildStamp -Now $now
    if ($actual -cne $case.Want) {
        throw "For UTC $($case.Utc), expected Beijing stamp '$($case.Want)', got '$actual'."
    }
    if ($actual -notmatch '^\d{8}-local$') {
        throw "Beijing stamp has an invalid format: $actual"
    }
}

Write-Output 'Beijing build stamp checks passed.'
