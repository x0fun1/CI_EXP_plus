# 重构前基线

生产代码基线：`bf05e8ff1c7cb4c588b7efd29ada90f0e9405b5c`（Release `build-4`）。审计分支：`refactor/hardcore-audit`。基线提交只增加测试、测量工具和记录。测试和基准均使用生成的音频、临时数据库或已有模型缓存，未操作用户素材、录音或模型安装目录。

测量机为 Windows amd64，Intel Core i5-12490F（12 逻辑处理器），Go 1.26.11、Wails 2.17.1、Node.js 24.14.0、FFmpeg 8.1.1。耗时取中位数，除非明确标注为单次测量。Go 的 B/op 与 allocs/op 不包含子进程的内存。首次受限运行遇到本机 HTTP 回环和 Windows 文件句柄限制；在普通本机环境重跑后 `go test ./... -count=1` 通过，墙钟耗时 12.53 s。`scripts/build-windows.ps1` 通过，墙钟 24.14 s，`CITrainer.exe` 为 17,236,480 字节。Wails 的生成器输出了 `Not found: time.Time`，因此这不是无诊断信息的构建。

| 受版本控制的源码 | 文件数 | 物理行 | 非空行 |
|---|---:|---:|---:|
| Go 生产 | 47 | 7,900 | 7,406 |
| Go 测试 | 15 | 2,751 | 2,652 |
| TypeScript（`frontend/src`） | 3 | 467 | 427 |
| Vue SFC（`frontend/src`） | 9 | 2,273 | 2,098 |

统计只包含 Git 跟踪的文件，排除依赖、构建产物和绑定生成目录。Vue 计入脚本、模板与样式。非空行包括注释，不把格式压缩计作优化。

## 防退化检查

| 链路 | 基线证据 |
|---|---|
| 便携布局、旧 DB/WAL 导入、跨目录迁移和回滚 | `TestPortableLayoutAndDefaultConfigurationFollowTheExecutable`、`TestPortableStartupImportsLegacyWithoutChangingSource`、`TestStorageChangedPathSurvivesRestartAndResets`、`TestStorageRollsBackWhenConfigCannotBeReplaced`。界面入口用隔离的 Wails 桥夹具；原生文件管理器入口单独保留。 |
| 素材导入、目录归类、回收站与过期 | `TestMaterialLibraryLifecycle`、`TestMaterialTrashExpiryRetainsYoungerItems`、`TestWorkspaceStartupCleansExpiredMaterialTrash`。 |
| 打点、录制、历史重练与原素材缺失 | `TestPracticeRecordingStreamingAndExport`、`TestRestartPracticeCreatesIndependentDraftWithMaterialPresets`、`TestRestartPracticeRejectsMissingSourcesAndStaleManagedCopies`。 |
| 原译融合、缓存、取消和本地双模型 | `TestReviewPipelineUsesExactInterleavedAudioAndReusesCache`、`TestCancelReviewWaitsForEngineReleaseAndKeepsMerge`、模型包安装及取消测试；固定 WAV 上两款已安装模型的真实识别见下表。 |
| LLM 五种协议、上下文预算、复盘与导出 | `TestProtocolAnalysisPersistsAlignedFeedback`、`TestBudgetKeepsNewestContextAndCurrentSegment`、`TestPracticeRecordingStreamingAndExport`。 |

## Go 基准

| 操作与夹具 | 耗时/次 | B/op | allocs/op |
|---|---:|---:|---:|
| 素材库大小：0 / 1,000 / 10,000 文件 | 0.290 / 54.911 / 1,015.362 ms | 3,121 / 719,568 / 7,218,168 | 49 / 14,062 / 140,073 |
| 迁移：256 × 64 KiB / 1 × 32 MiB | 1,428.551 / 202.860 ms | 4,437,552 / 718,860 | 66,834 / 1,490 |
| 素材列表：根、指定文件夹、回收站 | 216.294 / 113.037 / 259.792 ms | 1,600,520 / 794,244 / 1,580,552 | 22,571 / 11,200 / 22,352 |
| 冷融合：PCM 4 段对 | 894.282 ms | 1,681,189 | 15,547 |
| 冷融合：PCM 16 段对 | 3,735.400 ms | 6,013,725 | 56,547 |
| 冷融合：AAC 16 段对 | 3,260.806 ms | 6,007,224 | 56,528 |
| 缓存融合 WAV：两处短片段，SenseVoice 每次冷加载 | 1,432.462 ms | 196,309 | 636 |
| 缓存融合 WAV：两处短片段，R2T2 每次冷加载 | 2,862.812 ms | 475,464 | 2,120 |
| LLM：192 段候选历史，取能放入预算的后缀 | 8.933 µs | 29,904 | 46 |
| LLM：16 KiB 原文重复占位符，超限请求被拒绝 | 623.769 µs | 2,999,834 | 37 |

```powershell
go test ./internal/service -run '^$' -bench '^BenchmarkAudit(GetStorageInfo|LibraryMigration|MaterialListing)$' -benchmem -benchtime=300ms -count=5
go test ./internal/service -run '^$' -bench '^BenchmarkAuditReviewMerge$' -benchmem -benchtime=3x -count=3
go test ./internal/service -run '^$' -bench '^BenchmarkAuditCachedASRReview$' -benchmem -benchtime=3x -count=3
go test ./internal/service -run '^$' -bench '^BenchmarkAuditPrompt' -benchmem -benchtime=250ms -count=5
```

真实 ASR 基准需要指定 `CI_TRAINER_AUDIT_SENSEVOICE_DIR` 与 `CI_TRAINER_AUDIT_YOUDAO_DIR`；Windows 测试程序需要配套的 Sherpa DLL。夹具排除下载与融合耗时，包含模型装载、两次识别、数据写入与关闭。文件迁移数值为同一盘符上的端到端复制校验；功能测试另覆盖跨盘。

PCM 16 段对的 Windows syscall 剖析中，`media.Run` 累计约 12.26 s（共 3 次融合），进程启动相关路径占主要开销。实际实现按 `2N+1` 启动 FFmpeg；该计数由调用路径推导。LLM 超限夹具的 `pprof -alloc_space` 中，`strings.Replacer` 和字符串写入占约 99.8% 的分配；这是采样累计分配，不是峰值常驻内存。

## 前端渲染

用 `audit/ui_benchmark.cjs`、本地 Vite 和无头 Edge，运行合成数据的 Wails 桥夹具，五轮中位数。耗时为点击到渲染稳定的近似值，不含后端 SQL/磁盘。Chrome timeline 可用同一脚本重新采集。

| 页面或动作 | 耗时/次 | `main` 中实际元素数 | 挂载条目数 |
|---|---:|---:|---:|
| 素材库：3,000 素材 + 80 文件夹 | 614.1 ms | 84,957 | 3,080 |
| 回收站：1,500 项 | 1,605.2 ms | 35,532 | 1,500 |
| 复盘：1,000 段 | 475.2 ms | 47,512 | 1,000 |
| 复盘：32 次更新任务 | 961.8 ms | 47,512 | 1,000 |
| 练习室：480 打点、4,000 波形峰值 | 245.5 ms | 2,950 | 480 |

详细的计时边界、内存指标和运行命令见 [UI 基线](ui_baseline.md)。表格使用在同一生产基线上用最终采样方法取得的数值。
