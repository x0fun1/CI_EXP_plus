# 缺陷到回归属性的映射

基线历史中，`git log --all --regexp-ignore-case --extended-regexp --grep='fix|bug|hotfix|panic|race|crash|修复|解决' -p` 唯一独立修复提交是 `c749f80`。早期功能集中在 `33f185a`；自动发布为 `ff9f293`，便携目录和素材迁移为 `bf05e8f`。表格区分已有明确修复、从功能提交追溯的风险，以及审计中新发现的反例。只读分析还检查了生成绑定、平台调用和失败回滚；未把所有防御式分支误称为独立历史缺陷。

| 证据来源 / 缺陷 | 守护用例 | 不变量 |
|---|---|---|
| `c749f80`：Xcode 把动态库路径误当成 `-verify_arch` 的额外架构 | `bash audit/test-macos-arch.sh`，固定种子 24103，48 个含空格与 Unicode 的路径，覆盖单、双架构 | 传给真实打包入口所用的函数时，文件路径作为完整首参数，选项后的参数只有架构。真实 Xcode 仍由 macOS CI 验证。 |
| `33f185a`：多协议复盘、JSON 转义及历史窗口边界；审计复现无效 UTF‑8 扩大输入 | `TestQuickPromptRetainsNewestWholeHistoryWithinBudget`（500 例，种子 17713）、`TestPromptBudgetRejectsInvalidUTF8BeforeJSONExpansion`、`TestProtocolAnalysisPersistsAlignedFeedback` | 成功结果等于穷举完整历史后缀中的最新可用窗口；保留当前段，重复占位符计入预算，协议响应检查后写回对应段。 |
| `33f185a`：模型下载、取消、解压与替换 | `TestQuickInterruptedModelTransfersNeverPublish`（24 个随机偏移、4 个指定边界，分别切断传输或取消，种子 41510）、`TestASRInstallRejectsInvalidPackages`、`TestASRInstallSelectAndDeleteModels` | 不完整包不能成为活动模型；不留下暂存，原活动模型的字节和租约不被破坏。 |
| `33f185a`：短音轨、时间轴、原译分段和导出 | `TestReviewPadsShortVideoAudioToExactSourceSpans`、`TestReviewTimelineProperty`、`TestReviewSampleClockProperty`、`TestReviewCacheSamplePartitionProperty`、`TestReviewMarkdownTextPairingProperty`、`TestReviewGeneratedRealFFmpegAlignment`、`TestReviewRejectsEmptyTargetAudioBeforeASR`。主种子 `0x4349455850`，详见 [音频属性测试](../internal/service/audit_audio_property_test.go) | 严格时间轴、包含静音的精确样本数、二元段落的反切与导出一致；非法或零样本输入不会发布融合。另有 4 个实跑 FFmpeg 的生成夹具。 |
| `bf05e8f`：库根变化、歧义相对路径、占用同名目标和中断迁移 | `TestPropertyManagedRelativePathsStayConfined`（192 个生成布局与 2,496 次非法或平台检查）、`TestPropertyLibraryMovesPreserveOrRollBackTheTree`（24 棵树）、`TestInterruptedLibraryMigrationCanRetry` | Unicode、空格、嵌套路径不能绕过根；复制或回滚后哈希、目录结构与已有文件符合快照。杀进程后允许安全重试。 |
| `33f185a`、`bf05e8f`：七天精度、回收站临时文件归属及历史兜底 | `TestPropertyTrashExpiryPreservesPracticeHistory`（种子 881201，72 个时间和历史组合）、`TestTrashRecoveryPreservesUntrackedPrefixMatch` | 只自动清理达到七整天的软删除文件；外部文件不因前缀被清除，关联记录和录音不丢失，重练有友好错误。 |
| `33f185a`：前端打点落盘、预览异步覆盖、文件夹拖拽、倒计时和原译对 | `npm --prefix frontend test`：6 项 fast-check，500 例/项，额外种子复跑 1,200 例/项；`audit/ui_state_regression.cjs` 实际 Edge 媒体回归。见 [前端属性列表](ui_properties.md) | 有效归一化、最早可达打点不可越过、仅真实内部拖拽、倒计时不提前归零、同一段原文与译文始终相邻。 |
| `ff9f293`：构建成功但手工触发时没有 Release | `actionlint`；发布工作流依赖两个成功的构建 job；以来自 `workflow_dispatch` 的真实 Release 校验最终门槛和四个文件 | 所有附件就绪才发布，任一个构建失败不能成功发布。此项不以随机 mock 代替真实 CI。 |

后端属性测试使用标准库 `testing/quick` 或显式固定种子的夹具。固定种子使失败可复现；最小反例保留为单独回归。所有验证使用临时文件和合成数据，无需真实 LLM 密钥。Windows 的符号链接子测试需要允许创建链接；本机权限不足时跳过该单例，其他路径测试照常执行。
