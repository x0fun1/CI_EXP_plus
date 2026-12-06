# Run after building frontend/dist. Uses a separate executable and data directory.
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$run = Join-Path $repo ('output/wails-smoke/' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $run | Out-Null
$main = Join-Path $repo 'main.go'
$source = [IO.File]::ReadAllText($main)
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
      } catch (err) {
        await bridge.Record(JSON.stringify({error: String(err)}));
      }
    })()`)
}
'@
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
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    while (!(Test-Path -LiteralPath $result) -and !$app.HasExited -and [DateTime]::UtcNow -lt $deadline) {
        Start-Sleep -Milliseconds 200
    }
    if (!(Test-Path -LiteralPath $result)) { throw "WebView2 did not report its binding result in $run." }
    $record = Get-Content -Raw -Encoding UTF8 -LiteralPath $result | ConvertFrom-Json
    if (!$record.portableStorage -or !$record.emptyHistory -or !$record.modelsPresent) {
        throw "Unexpected real Wails bridge response: $(ConvertTo-Json -Compress -InputObject $record)"
    }
    Write-Output 'WebView2 called the real storage, session and ASR bindings without generated files.'
} finally {
    if ($app -and !$app.HasExited) {
        if (!$app.CloseMainWindow() -or !$app.WaitForExit(3000)) { Stop-Process -InputObject $app }
    }
    $env:CI_TRAINER_DATA_DIR = $previousData
    $env:CI_TRAINER_SMOKE_RESULT = $previousResult
    Pop-Location
}
