# Run after building frontend/dist. Uses a separate executable and data directory.
param([switch] $Simultaneous)
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$run = Join-Path $repo ('output/wails-smoke/' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $run | Out-Null
$main = Join-Path $repo 'main.go'
$source = [IO.File]::ReadAllText($main)
$source = $source.Replace('import (', 'import (' + "`n`t" + '"context"')
$source = $source.Replace('"github.com/wailsapp/wails/v2/pkg/options/windows"', '"github.com/wailsapp/wails/v2/pkg/options/windows"' + "`n`t" + '"github.com/wailsapp/wails/v2/pkg/runtime"')
$source = $source.Replace('B75D98DC-E3A5-4393-BD6B-C27E25E01170', [Guid]::NewGuid().ToString())
$source = $source.Replace('OnStartup:', 'OnDomReady: auditSmoke,' + "`n`t`t" + 'OnStartup:')
$source = $source.Replace('Bind: []any{', 'Bind: []any{&BridgeSmoke{},')
$source += @'

type BridgeSmoke struct{}

func (*BridgeSmoke) Record(result string) error {
    return os.WriteFile(os.Getenv("CI_TRAINER_SMOKE_RESULT"), []byte(result), 0600)
}

func auditSmoke(ctx context.Context) {
    runtime.WindowExecJS(ctx, `(async () => {
      const bridge = window.go.main.BridgeSmoke;
      try {
        const services = window.go.service;
        const storage = await services.StorageService.GetStorageInfo();
        const sessions = await services.SessionService.ListSessions();
        const models = await services.ASRModelManager.ListASRModels();
        await bridge.Record(JSON.stringify({
          portableStorage: storage.isDefaultLibrary && storage.libraryBytes === 0,
          emptyHistory: (sessions ?? []).length === 0,
          modelsPresent: models.map(m => m.id).sort().join(',') === 'sense-voice-small,youdao-r2t2'
        }));
        window.runtime.Quit();
      } catch (err) {
        await bridge.Record(JSON.stringify({error: String(err), detail: err.stack, page: document.body.innerText.slice(0, 520)}));
      }
    })()`)
}
'@
if ($Simultaneous) {
    $video = Join-Path $run 'original.mp4'
    & ffmpeg -nostdin -hide_banner -loglevel error -f lavfi -i 'color=c=black:s=320x180:r=12:d=26' -f lavfi -i 'sine=frequency=330:sample_rate=16000:duration=26' -c:v libx264 -pix_fmt yuv420p -c:a aac $video
    if ($LASTEXITCODE -ne 0) { throw 'Unable to prepare local video fixture.' }
    $script = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'wails-simultaneous.js'))
    $script = $script.Replace('SMOKE_VIDEO_PATH', (ConvertTo-Json -InputObject $video -Compress))
    $source = $source.Replace('portableStorage: storage.', 'captured: await (' + $script + ')(services), portableStorage: storage.')
}
$encoding = [Text.UTF8Encoding]::new($false)
$virtualMain = Join-Path $run 'main.go.txt'
$overlay = Join-Path $run 'overlay.json'
[IO.File]::WriteAllText($virtualMain, $source, $encoding)
$replacements = @{}
$replacements[$main] = $virtualMain
[IO.File]::WriteAllText($overlay, (@{ Replace = $replacements } | ConvertTo-Json -Compress), $encoding)
$exe = Join-Path $run 'CITrainer-smoke.exe'
$result = Join-Path $run 'result.json'
$previousData = $env:CI_TRAINER_DATA_DIR
$previousResult = $env:CI_TRAINER_SMOKE_RESULT
Push-Location -LiteralPath $repo
try {
    & go build -overlay $overlay -tags production -ldflags '-H windowsgui' -o $exe .
    if ($LASTEXITCODE -ne 0) { throw 'The Wails runtime smoke build failed.' }
    $env:CI_TRAINER_DATA_DIR = Join-Path $run 'data'
    $env:CI_TRAINER_SMOKE_RESULT = $result
    $app = Start-Process -FilePath $exe -WorkingDirectory $run -PassThru -WindowStyle Hidden
    $deadline = [DateTime]::UtcNow.AddSeconds(60)
    while (!(Test-Path -LiteralPath $result) -and !$app.HasExited -and [DateTime]::UtcNow -lt $deadline) {
        Start-Sleep -Milliseconds 200
    }
    if (!(Test-Path -LiteralPath $result)) { throw "WebView2 did not report its binding result in $run." }
    $record = Get-Content -Raw -Encoding UTF8 -LiteralPath $result | ConvertFrom-Json
    if (!$record.portableStorage -or !$record.emptyHistory -or !$record.modelsPresent) {
        throw "Unexpected real Wails bridge response: $(ConvertTo-Json -Compress -InputObject $record)"
    }
    Write-Output 'WebView2 called the real storage, session and ASR bindings without generated files.'
    if ($Simultaneous) {
        if (!$record.captured) { throw 'Simultaneous capture was not exercised.' }
        if (!$app.WaitForExit(8000)) { throw 'The live recording prevented a graceful close.' }
        $verifyClose = @'
const {DatabaseSync} = require('node:sqlite')
const {statSync} = require('node:fs')
const {join} = require('node:path')
const [root, id] = process.argv.slice(1)
const db = new DatabaseSync(join(root, 'data.db'), { readOnly: true })
const rows = db.prepare("SELECT status, target_audio_path, target_duration_ms, source_end_ms FROM sessions s JOIN segments r ON s.id=r.session_id WHERE s.practice_mode='simultaneous' AND s.id=?").all(id)
db.close()
const row = rows[0]
if (rows.length !== 1 || row.status !== 'practicing' || row.source_end_ms < 550 ||
    row.source_end_ms !== row.target_duration_ms || statSync(join(root, row.target_audio_path)).size !== 44 + row.target_duration_ms * 32) {
  throw new Error('Closing the window lost the active recording')
}
console.log('Recovered ' + row.source_end_ms + ' ms of uncommitted speech after window close.')
'@
        & node --disable-warning=ExperimentalWarning -e $verifyClose $env:CI_TRAINER_DATA_DIR $record.captured.closeId
        if ($LASTEXITCODE -ne 0) { throw 'The recording from the closed window was not recoverable.' }
        # Mic oscillator is 660 Hz, video is 330 Hz. Check the middle of each
        # window to exclude device startup and any terminal padding.
        $session = Join-Path $run ('data/sessions/' + $record.captured.sessionId)
        foreach ($file in Get-ChildItem -LiteralPath $session -Filter 'seg_*.wav') {
            $bytes = [IO.File]::ReadAllBytes($file.FullName)
            $samples = ($bytes.Length - 44) / 2
            $start = [int]($samples * 0.2)
            $end = [int]($samples * 0.8)
            $crossings = 0
            $previous = 0
            for ($sample = $start; $sample -lt $end; $sample++) {
                $value = [BitConverter]::ToInt16($bytes, 44 + $sample * 2)
                if ($value -gt 0 -and $previous -le 0) { $crossings++ }
                $previous = $value
            }
            $frequency = [Math]::Round($crossings * 16000 / ($end - $start), 2)
            if ([Math]::Abs($frequency - 660) -gt 5) { throw "Unexpected microphone pitch in $($file.Name): $frequency Hz" }
            Write-Output "$($file.Name) recorded $frequency Hz"
        }
        Write-Output ($record.captured | ConvertTo-Json -Compress)
    }
} finally {
    if ($app -and !$app.HasExited) {
        if (!$app.CloseMainWindow() -or !$app.WaitForExit(3000)) { Stop-Process -InputObject $app }
    }
    $env:CI_TRAINER_DATA_DIR = $previousData
    $env:CI_TRAINER_SMOKE_RESULT = $previousResult
    Pop-Location
}
