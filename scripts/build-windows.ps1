param(
    [string] $ModelDirectory,
    [switch] $BundleFFmpeg,
    [string] $ReleaseDirectory
)

$ErrorActionPreference = 'Stop'
$project = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$release = $PSBoundParameters.ContainsKey('ReleaseDirectory')
if ($release -and ([string]::IsNullOrWhiteSpace($ReleaseDirectory) -or $ModelDirectory -or $BundleFFmpeg)) {
    throw 'Supply a release directory without -ModelDirectory or -BundleFFmpeg.'
}
$previousEnvironment = @{}
foreach ($name in @('Path', 'CGO_ENABLED', 'CI_TRAINER_DATA_DIR', 'CI_TRAINER_NSIS_RUNTIME_DIR', 'CI_TRAINER_NSIS_INSTALLER')) {
    $previousEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}
$scratch = $null
$placeholder = $null
Push-Location -LiteralPath $project
try {
    $go = (Get-Command go.exe -ErrorAction Stop).Source
    $wails = (Get-Command wails.exe -ErrorAction Stop).Source
    $architecture = & $go env GOARCH
    if ($LASTEXITCODE -ne 0 -or !$architecture) { throw 'Could not determine the Go target architecture.' }
    if ($release -and $architecture -ne 'amd64') { throw 'Windows releases are built with the amd64 Go and C toolchains.' }
    $nativePlatform = switch ($architecture) {
        'amd64' { 'x86_64-pc-windows-gnu' }
        'arm64' { 'aarch64-pc-windows-gnu' }
        default { throw "Unsupported Windows architecture: $architecture" }
    }
    $env:CGO_ENABLED = '1'
    $nativeModule = 'github.com/k2-fsa/sherpa-onnx-go-windows'
    & $go mod download $nativeModule
    if ($LASTEXITCODE -ne 0) { throw 'Could not download the sherpa-onnx runtime.' }
    $moduleDir = & $go list -m -f '{{.Dir}}' $nativeModule
    if ($LASTEXITCODE -ne 0 -or !$moduleDir) { throw 'Could not locate the sherpa-onnx runtime.' }
    $nativeLib = Join-Path $moduleDir "lib\$nativePlatform"
    $runtimeFiles = @('sherpa-onnx-c-api.dll', 'onnxruntime.dll')
    foreach ($dll in $runtimeFiles) {
        if (!(Test-Path -LiteralPath (Join-Path $nativeLib $dll) -PathType Leaf)) { throw "Missing runtime library: $dll" }
    }
    $env:Path = "$nativeLib;$env:Path"

    $output = Join-Path $project 'build\bin'
    New-Item -ItemType Directory -Path $output -Force | Out-Null
    $output = (Resolve-Path -LiteralPath $output).Path
    $scratch = Join-Path $output ('.windows-build-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $scratch | Out-Null
    $env:CI_TRAINER_DATA_DIR = Join-Path $scratch 'app-data'

    $dist = Join-Path $project 'frontend\dist'
    New-Item -ItemType Directory -Path $dist -Force | Out-Null
    if (!(Get-ChildItem -LiteralPath $dist -Force | Select-Object -First 1)) {
        # Wails builds the binding generator before compiling the frontend.
        $placeholder = Join-Path $dist '.wails-build-placeholder'
        New-Item -ItemType File -Path $placeholder | Out-Null
    }

    $buildArgs = @('build', '-platform', "windows/$architecture", '-nosyncgomod')
    if ($release) {
        if (!(Get-Command makensis.exe -ErrorAction SilentlyContinue)) {
            foreach ($programs in @(${env:ProgramFiles(x86)}, $env:ProgramFiles)) {
                if (!$programs) { continue }
                $nsisDir = Join-Path $programs 'NSIS'
                if (Test-Path -LiteralPath (Join-Path $nsisDir 'makensis.exe') -PathType Leaf) {
                    $env:Path = "$nsisDir;$env:Path"
                    break
                }
            }
        }
        if (!(Get-Command makensis.exe -ErrorAction SilentlyContinue)) { throw 'Install NSIS and place makensis.exe on PATH.' }
        $installerName = 'CI_EXP_plus-windows-amd64-installer.exe'
        $portableName = 'CI_EXP_plus-windows-amd64-portable.zip'
        $installer = Join-Path $scratch $installerName
        $env:CI_TRAINER_NSIS_RUNTIME_DIR = $nativeLib
        $env:CI_TRAINER_NSIS_INSTALLER = $installer
        $buildArgs += @('-nsis', '-installscope', 'user')
    }

    & $wails @buildArgs
    if ($LASTEXITCODE -ne 0) { throw 'Wails build failed.' }

    $executable = Join-Path $output 'CITrainer.exe'
    if (!(Test-Path -LiteralPath $executable -PathType Leaf)) { throw 'Wails did not produce CITrainer.exe.' }
    foreach ($dll in $runtimeFiles) {
        Copy-Item -LiteralPath (Join-Path $nativeLib $dll) -Destination $output -Force
    }
    if ($release) {
        if (!(Test-Path -LiteralPath $installer -PathType Leaf)) { throw 'Wails did not produce the NSIS installer.' }
        $portable = Join-Path $scratch $portableName
        $payload = @($executable) + @($runtimeFiles | ForEach-Object { Join-Path $output $_ })
        Compress-Archive -LiteralPath $payload -DestinationPath $portable -CompressionLevel Optimal

        New-Item -ItemType Directory -Path $ReleaseDirectory -Force | Out-Null
        $releasePath = (Resolve-Path -LiteralPath $ReleaseDirectory).Path
        Copy-Item -LiteralPath $portable, $installer -Destination $releasePath -Force
        Write-Output (Join-Path $releasePath $portableName)
        Write-Output (Join-Path $releasePath $installerName)
        return
    }
    if ($BundleFFmpeg) {
        foreach ($tool in @('ffmpeg.exe', 'ffprobe.exe')) {
            $path = (Get-Command $tool -ErrorAction Stop).Source
            $file = Get-Item -LiteralPath $path
            if ($file.LinkType -eq 'SymbolicLink' -and $file.Target) { $path = [string]($file.Target | Select-Object -First 1) }
            Copy-Item -LiteralPath $path -Destination $output -Force
        }
    }
    if ($ModelDirectory) {
        $source = (Resolve-Path -LiteralPath $ModelDirectory).Path
        $model = @('model.int8.onnx', 'model.onnx') | Where-Object { Test-Path -PathType Leaf -LiteralPath (Join-Path $source $_) } | Select-Object -First 1
        if (!$model -or !(Test-Path -PathType Leaf -LiteralPath (Join-Path $source 'tokens.txt'))) {
            throw 'The supplied model directory must contain model.int8.onnx or model.onnx, and tokens.txt.'
        }
        $target = Join-Path $output 'models\sensevoice'
        New-Item -ItemType Directory -Path $target -Force | Out-Null
        # Refuse to leave an older model that would take precedence over the requested one.
        if ($model -eq 'model.onnx' -and (Test-Path -LiteralPath (Join-Path $target 'model.int8.onnx'))) {
            throw 'Remove the existing INT8 model from build/bin/models/sensevoice before switching to FP32.'
        }
        foreach ($name in @($model, 'tokens.txt', 'README.md', 'LICENSE')) {
            $file = Join-Path $source $name
            if (Test-Path -PathType Leaf -LiteralPath $file) { Copy-Item -LiteralPath $file -Destination $target -Force }
        }
        foreach ($name in @('zh.wav', 'en.wav')) {
            $file = Join-Path $source "test_wavs\$name"
            if (Test-Path -PathType Leaf -LiteralPath $file) {
                $testDir = Join-Path $target 'test_wavs'
                New-Item -ItemType Directory -Path $testDir -Force | Out-Null
                Copy-Item -LiteralPath $file -Destination $testDir -Force
            }
        }
    }
    Write-Output $executable
} finally {
    Pop-Location
    foreach ($name in $previousEnvironment.Keys) {
        [Environment]::SetEnvironmentVariable($name, $previousEnvironment[$name], 'Process')
    }
    if ($placeholder -and (Test-Path -LiteralPath $placeholder -PathType Leaf)) {
        Remove-Item -LiteralPath $placeholder
    }
    if ($scratch -and (Test-Path -LiteralPath $scratch -PathType Container)) {
        $resolvedScratch = (Resolve-Path -LiteralPath $scratch).Path
        $directory = Get-Item -LiteralPath $resolvedScratch
        if ($directory.Parent.FullName -ieq $output -and $directory.Name.StartsWith('.windows-build-') -and
            (($directory.Attributes -band [IO.FileAttributes]::ReparsePoint) -eq 0)) {
            Remove-Item -LiteralPath $resolvedScratch -Recurse -Force
        }
    }
}
