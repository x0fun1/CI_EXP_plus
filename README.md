# 口译练习室 · CI_EXP_plus

使用 Wails v2、Go、Vue 3、TypeScript 和 Tailwind CSS 构建的本地口译练习软件，支持交替传译和同声传译。原文按导入格式完整保留。新译文录音保存为 48 kHz 单声道、256 kbps MP3，旧版 WAV 可继续回听和导出。SQLite 记录场次模式、原文时间范围和复盘文稿。

## 使用

可以在 [GitHub Releases](https://github.com/x0fun1/Interpreting-exp-plus/releases) 下载便携版或安装版。各发行包都包含 SenseVoice 所需的本地运行库；模型权重和 FFmpeg/FFprobe 均在设置中按需下载，并保存在应用数据目录。

Windows 需要 WebView2。应用优先使用「设置 → 运行依赖」下载到 `data/bin/` 的 FFmpeg 和 FFprobe，也可回退到系统 `PATH`。首次导入或导出时若尚未就绪，可从提示按钮直接前往下载。便携 ZIP 解压后保留其中的程序和运行库；使用 macOS DMG 时，将 `.app` 复制到自己的可写目录（例如 `~/Applications`），不要直接从磁盘映像启动。macOS 的 CI 构建使用临时签名，未提交 Apple 公证。

在右上角点击「交传」或「同传」。软件记住上次选择，新建、打开未录音的草稿和「重新练习」都会使用这个模式。已有录音的场次按原模式续练或复盘。旧版练习保留为交传。

点击素材库卡片的「开始练习」，或在工作台拖入音视频。导入的文件会复制到当前素材库。工作台优先展示上次未完成的练习和已保存位置。点顶栏左侧的侧栏按钮可切换图标或文字导航。

素材库支持网格与列表视图。按 **Ctrl+F** 或 **⌘F** 搜索当前目录，右键素材可开始练习、查看练习记录、移动或移入回收站。单个素材移入回收站后可立即撤销。「打开素材库位置」和「清空素材库」在「更多操作」中。

### 同声传译

1. 戴上耳机，避免麦克风录进原声。可在第一次录音前拖到练习起点。点击「开始同传」或按 **Space**，原文按原速播放，麦克风同步录制译文。调节原文音量只影响监听。
2. **Space** 同时暂停或继续。约每 20 秒自动保存一次，播放不会中断。暂停时也会保存进度，可以从工作台续练。首次录音后锁定时间轴，保持两轨对齐。
3. 按 **Enter** 或点「结束并复盘」提前结束。原文自然播完后，麦克风会再录 5 秒，留出最后一句的时间。也可按 **Enter** 立即收尾。
4. 在「同步回听」中切换「双声道」「仅原文」「仅译文」。点「导出」选择双声道 MP3（左原文、右译文），或选「原文与译文分轨」，一次导出等长的「原文.mp3」和「译文.mp3」。仅导出练习过的区间，原文结束后用静音补齐译文尾部。

### 交替传译

1. 在练习室选择「实时盲听」或「预设打点」。可手动打点、拖动虚线调整，或点击「自动打点」检测超过 2.5 秒的空白停顿。已有打点时会先询问是否替换。
2. 按 **Space** 暂停原文并开始口译。到达预设打点或原声末尾也会自动开始录音。按 **Enter** 保存译文并播放下一段。复盘支持原文、译文交错的融合 MP3。
3. 长录音每 20 秒保存一片 MP3。结束本段时，软件会把分片和末尾的录音合成一段译文。若意外退出，从工作台点「继续练习」可恢复已写入的分片。最近一次保存之后的声音可能丢失。

两种模式都支持逐段回听、独立识别原文和译文、AI 诊断、导出完整译文 MP3 和 Markdown。复盘中的「重新练习」会创建新场次，保留原记录。同传不使用或修改交传打点。识别完成后，点「识别详情」可重新识别。点「AI 诊断」选择模型和提示词，再启动诊断。使用远程模型时，原文、译文与上下文会发送给所选服务，录音留在本地。

原文可导入 MP3、WAV、M4A、AAC、FLAC、OGG、Opus、WMA、AIFF 等音频和 MP4、MOV、MKV、WebM、AVI、M4V、WMV、TS、MPEG、FLV 等含音轨的视频。原文件采用流式播放。如果系统 WebView 无法直接解码，程序会用 FFmpeg 生成本地兼容预览。实际支持取决于本机 FFmpeg 的解码器和源文件。

### 多次练习对比

从素材卡片的双栏图标、工作台的「对比」按钮或复盘页的「多次练习对比」进入。点「再练一次」会按右上角模式打开新场次。请使用同一份库内素材，重复导入的同名文件会单独管理。

选择 A、B 两次练习，切换原文区间即可回听两版录音、阅读文稿并查看已有的 AI 评分。片段按原文时间对齐，打点不同的场次会显示各自的完整片段。点「连听 A → B」可依次播放两版译文。同一区间且文字一致时共用一份原文。只有练习模式、原文起止时间均一致且两次都有报告时才会显示评分、漏译和错译的差值。均分只统计有评分的片段。删除前会显示该次练习的日期和模式，确认后永久移除该场次的录音和报告，原素材和其他练习保留。

256 kbps 录音每小时约 115.2 MB。原素材、原译融合复盘缓存和手动导出文件另计。录音和导出需要含 libmp3lame 的 FFmpeg。合并和识别期间会使用临时音频数据，识别以 16 kHz 运行，处理结束后清理临时文件。

## 便携存储与迁移

数据库、配置、录音、融合音频、ASR 模型和托管运行依赖放在程序旁的 `data/`；默认素材库为同级的 `library/`。macOS 上，可写目录中的 `.app` 使用同级数据目录；安装在 `/Applications` 等不可写位置时，数据改存于 `~/Library/Application Support/CI_EXP_plus/data/` 和 `library/`。升级启动时会把旧 `.app` 旁的数据复制到新位置并保留来源。请将应用安装或解压到可写位置；搬动便携版前先关闭应用，并带上数据目录和素材库。开发测试可通过 `CI_TRAINER_DATA_DIR` 指定隔离目录。

「设置 → 存储与路径管理」可以查看和打开目录，也可以更改素材库位置或恢复默认。应用会先复制并校验全部文件（包括回收站中的素材），再切换路径和清理旧目录。迁移过程中请保持两块磁盘连接，且不要用其他程序修改正在迁移的文件。素材库工具栏也提供「打开素材库位置」。

升级时，如果程序旁还没有数据库，应用会自动复制旧版应用数据，并保留旧目录作为备份。请先退出旧版程序，并预留存放数据库、模型和素材副本的空间。此后的练习、设置和下载保存在便携目录。

## 素材库和回收站

- 素材库支持中英文名称自然排序和升序/降序偏好。可在根目录将素材卡片拖到文件夹上归类，也可多选素材后批量移动；在文件夹内将卡片拖到面包屑的「全部素材」，即可移回根目录。
- 「清空素材库」把所有素材和文件夹移入回收站。恢复文件夹会恢复当时随它一起移入回收站的素材。单独恢复素材时，如果原文件夹仍在回收站或已删除，素材会回到根目录。
- 文件和文件夹移入回收站满 7 天后即可自动清理。应用启动时检查一次，运行期间每 6 小时再检查一次。
- 「彻底删除」和「清空回收站」会移除应用托管的文件。历史练习的录音、文稿和打点仍保存在场次里，但可能无法回听已彻底删除的原声。移动素材库时，已导入的原声会随素材库切换位置。

## 本地识别与诊断

- 在「设置 → 本地语音识别」选择 SenseVoice-Small（安装约 240 MB）或网易有道 Confucius4-R2T2（安装约 1.5 GB），点击「一键下载并启用」。软件校验下载文件并安装到 `models/sense-voice-small` 或 `models/youdao-r2t2`。默认源为发布方的 GitHub / Hugging Face；国内镜像使用 HF-Mirror 或 ModelScope，随有道模型安装的 CPU 运行时仍来自 GitHub。旧版已配置的 SenseVoice 可在首次安装时复制到新目录。
- 进入已完成场次的复盘后自动分别识别原文和译文，识别只在本机执行。未启用模型时仍可回听和导出音频。切换模型后，点击「重新识别」可复用已缓存的音频。
- 有道引擎使用发布方的 [GGUF 量化权重](https://huggingface.co/netease-youdao/Confucius4-R2T2-GGUF) 和随模型自动下载的 [llama.cpp CPU 运行时](https://github.com/ggml-org/llama.cpp/releases/tag/b13024)。Windows 上使用有道引擎需要与系统架构对应的 [Microsoft Visual C++ 运行库](https://learn.microsoft.com/zh-cn/cpp/windows/latest-supported-vc-redist)。权重按[网易模型使用许可](https://github.com/netease-youdao/Confucius4-R2T2/blob/master/MODEL_LICENSE)提供。
- 诊断支持 OpenAI 兼容（Chat Completions）、OpenAI Responses、Anthropic、Gemini 和 Ollama。Base URL 可填标准版本前缀或完整生成端点，例如 `https://api.openai.com/v1`、`https://api.anthropic.com/v1`、`https://generativelanguage.googleapis.com/v1beta` 或 `http://localhost:11434`。使用 Ollama 的 OpenAI 兼容接口时可填写 `/v1`。
- 使用 Responses API 时，在「设置 → 大语言模型」的「接口协议」中选择「OpenAI Responses」。官方 Base URL 为 `https://api.openai.com/v1`，也可填写完整的 `/v1/responses` 端点。填写 API Key 和支持 Responses 的模型名称后，可先测试连接，再保存配置用于复盘诊断。
- 诊断请求会发往所选模型的地址，包含当前片段的文稿和滑动窗口内的前序原文。应用为输出预留 Token，对输入采用 UTF-8 字节数加消息开销的保守估算。当上下文预算不足时，从最早的历史段开始移除。
- Windows 使用 DPAPI 保护 API Key；把应用搬到另一台电脑或切换 Windows 账户后，可能需要重新输入密钥。其他平台使用 AES-GCM，密钥与便携数据保存在一起。

## 从源码构建

这个仓库固定使用 Wails 2.17.1，需 Go 1.26 或更新版本、Node.js 20.19+ 或 22.12+，以及带 `libmp3lame` 和 `libx264` 的 FFmpeg。在 Windows 上还需 WebView2 和 MinGW 兼容编译器，例如 LLVM MinGW 的 `clang` 或 MSYS2 MinGW 的 `gcc`。SQLite 使用纯 Go 的 `modernc.org/sqlite`。Wails 和 SenseVoice 原生库的构建需要 CGO。

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.1
$env:Path = "$(go env GOPATH)\bin;$env:Path"
.\scripts\build-windows.ps1
```

脚本把 Wails 可执行文件和原生 DLL 输出到 `build/bin`。普通本地构建可用 `-BundleFFmpeg` 从 `PATH` 复制 FFmpeg 与 FFprobe。要生成发行包，请安装 NSIS 并运行 `./scripts/build-windows.ps1 -ReleaseDirectory build/release`，生成 Windows x64 便携 ZIP 和 NSIS 安装程序。

在 macOS 上安装 Xcode Command Line Tools、Go、Node.js 和 Wails CLI 后，可运行 `bash scripts/build-macos.sh build/release`，生成通用架构的 `.app`、便携 ZIP 和带 Applications 快捷方式的 DMG。首次录音时需要允许麦克风访问。

在 [Actions → Build desktop packages](https://github.com/x0fun1/Interpreting-exp-plus/actions/workflows/build-release.yml) 手动运行，或推送到 `main`，工作流会在 Windows 和 macOS 构建都成功后自动发布 GitHub Release。标签触发仍兼容人工推送的 `v*` 版本标签。自动构建的 Release 名称、Tag 与四个产物使用北京日期和 Actions 运行编号（如 `build 20261213-r11`、`build-20261213-r11`）。

- `CI_EXP_plus-<日期-运行编号>-windows-amd64-portable.zip`
- `CI_EXP_plus-<日期-运行编号>-windows-amd64-installer.exe`
- `CI_EXP_plus-<日期-运行编号>-macos-universal-portable.zip`
- `CI_EXP_plus-<日期-运行编号>-macos-universal-installer.dmg`

这四个发行包不含模型权重或 FFmpeg 可执行文件；FFmpeg 与 FFprobe 可在设置中校验或一键下载到本地数据目录。

前端检查使用 `npm ci` 和 `npm run build`，工作目录为 `frontend`。Go 检查使用 `go test ./...`。Windows 上运行 Go 测试前，需要将 `sherpa-onnx-go-windows` 模块中对应架构的 `lib` 子目录加入 `PATH`。

Windows 下构建前端后可运行 `./audit/wails-smoke.ps1 -Simultaneous`（Node 24）。测试在独立目录生成视频，用合成音验证真实 WebView2 录音、后台保存、暂停续录、双轨回听及退出保存。将 `CI_TRAINER_AUDIT_SENSEVOICE_DIR` 指向带有 `test_wavs` 的 SenseVoice 模型目录，可运行 `TestSimultaneousLiveVideoASR` 检查中英文独立识别。

如需验证真实模型下载与 CPU 识别，将 `CI_TRAINER_ASR_TEST_SAMPLES` 指向 SenseVoice 官方样本的 `test_wavs` 目录，再运行 `go test ./internal/service -run '^TestLiveASRReview$' -timeout 20m -v`。这个可选测试会在临时目录下载约 1.6 GB 的模型，并对同一份融合 MP3 依次运行两款模型。Windows 上若系统预装了不同版本的 ONNX Runtime，可先用 `go test -c` 编译测试程序，将构建产物中的两个原生 DLL 放在该测试程序旁边，再运行测试程序并传入 `-test.run=TestLiveASRReview`、`-test.timeout=20m` 和 `-test.v`。
