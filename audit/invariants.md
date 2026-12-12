# 关键链路不变量与证据

下文区分程序可强制的不变量、针对特定反例的实测和环境假设。竞态检测只覆盖执行过的路径，不能证明任意 OS、文件系统或原生模型都不存在错误。反例使用合成材料、临时数据库及受控故障注入。

## 素材、迁移与回收站

- **路径归属**：对托管记录，`stored_path` 是非空合法相对路径；`ResolveMaterialAbsPath` 校验解析路径仍在活动库中，HTTP 读取和删除由 `os.Root` 限定。旧版外部记录只在 `legacy_external_path` 保留，既不作为托管删除目标，也不会借迁移成为托管文件。`TestStoredMediaPathsCannotEscapeTheirOwningDirectories` 和 `TestLibraryMovePreservesLegacyExternalReferences` 覆盖边界。外部应用任意修改素材、卸载磁盘或在路径验证后替换文件，是运行时错误条件，不是可由 SQLite 约束消除的状态。
- **迁移提交**：正常的迁移要求 `新目录文件 == 旧目录文件`（逐文件 SHA-256），才能写入配置并切换活动库。`Workspace.files` 排斥应用内导入、移除、录制提交和后台回收站清理；`libraryRead` 保护切换前仍在读源文件的操作。提交前失败不可删除源，提交后只清理仍能验证的源文件。适用条件是软件独占托管写入口且底层存储兑现写入、同步和重命名承诺；例如硬盘故障可能使任意已写入数据不可读。
- **7 天边界**：自动删除必须满足 `is_deleted && deleted_at <= now - 7×24h`，手工彻底删除独立。基线用 SQLite `julianday` 转换会把截止线后 100 微秒的文件与边界归到同一毫秒；把 `TestMaterialTrashExpiryRetainsYoungerItems` 的夹具移至该边界即复现误删。用精确日期比较避免将未满期限的素材交给物理删除。历史场次保留 `material_id`、录音及打点；原声被移除后 `TestRestartPracticeRejectsMissingSourcesAndStaleManagedCopies` 检查重练友好报错，不回退到旧副本。
- **迁移中断和暂存归属**：`TestInterruptedLibraryMigrationCanRetry` 真实终止在写完目标文件、提交配置之前的子进程，再重启应用。现在旧根仍有效；重试只复用 SHA-256 相同的已发布文件，拒绝覆盖被修改的目标。`TestCommittedLibraryMoveReopensAndCanReset` 覆盖提交后旧副本仍存在的情况。`TestTrashRecoveryPreservesUntrackedPrefixMatch` 复现了仅凭名称前缀误删无记录文件，现只删除本次事务拥有的暂存对象；无法证明归属的旧副本保留。断电恢复面向可验证重试，不承诺跨文件系统的完全原子提交。

## 练习与复盘状态

录制完成并提交场次后，`ProcessSessionForReview` 才能运行。一个 `ReviewService` 的 job 由互斥保护；取消等待运行任务结束。合成 IPC 与真实 Edge 媒体路径上已复现三项基线问题：晚到的 URL 覆盖兼容预览；导入等待期间旧场次打开麦克风；手动按键赶在 RAF 前越过较早打点。浏览器回归和状态约束见 [前端状态审计](ui_invariants.md)。

## 采样轴与双向映射

新的融合要求每个输入属于当前场次，`seq_index` 严格递增且 `0 <= start_ms < end_ms <= duration_ms`，前一段的 `end_ms <= 当前 start_ms`；允许未练习间隙。以前可接受非法序号、重叠或越界，并可能在验证失败前已生成中间音频。另一个最小反例是 1 秒视频只有 0.2 秒音轨：`[800,1000)` 原实现为 0 样本，`[100,300)` 仅 2,496 样本，合法区间应各有 3,200 样本。现在按 16 样本/ms 修齐原文音轨，译文由验证后的 PCM 样本数确定。

设 `p` 为已写的累计样本，第 `i` 对的原文和译文长度分别为 `S_i`、`T_i`。依次写入 `[p,p+S_i)` 和 `[p+S_i,p+S_i+T_i)`，再更新 `p`，得到有序、无重叠、覆盖文件的半开区间；ASR 使用整数样本偏移，毫秒只是可单调投影的展示。对于已有且可验证的旧缓存，按实际采样边界继续复用。数据库把场次路径和全部边界放入同一事务；文件验证及提交完成后才允许装载 ASR。合并期间注入 SQL 触发器失败的用例验证第二段报错后首段的偏移也不会提交。

## 模型文件及本地推理

下载、替换、删除及活动模型租约由 `ASRModelManager.mu` 串行化。安装包在独立目录写入，长度与 SHA-256 通过后才发布；`inUse[id] > 0` 时不允许覆盖、卸载该模型。活动模型切换只更新配置，不释放使用旧模型的任务。SenseVoice 原生句柄在独立进程，R2T2 只在回环端口提供子进程服务；原生失败可作为识别错误返回。`TestASRInstallSelectAndDeleteModels` 和 `TestCancelReviewWaitsForEngineReleaseAndKeepsMerge` 验证租约及退出顺序。并发压力与原生进程生命周期的范围见属性测试映射和性能报告。

常驻引擎只有一个槽位，运行时由当前复盘独占；空闲时仍持有模型目录租约。删除或修复会先关停空闲引擎，再重检模型状态并修改目录；切换选项只标记仍在使用的旧引擎，等该任务退出才关闭。`TestASRManagerRespectsResidentEngineLease` 在关停回调时检查权重仍在旧目录，并覆盖就绪模型激活、在用模型拒绝删除和空闲模型修复。`TestResidentReviewReusesModelAndDropsCanceledProcess` 验证取消后先退出进程，再释放租约并重新装载。

## LLM 协议与预算

设 `B = MaxContextTokens - MaxOutputTokens`。对于成功生成的提示词，两个有效 UTF‑8 字符串必须满足 `len(system)+len(user)+48 <= B`，模板重复插入的历史也按次数收费，保留满足预算的最新连续后缀。分隔符和协议角色开销纳入本地保守估计。实际 Token 数仍由各服务的 tokenizer 决定；这个约束不声称 HTTP JSON 转义字节或不同提供商的 Token 数精确等于本地单位。`TestPromptBudgetRejectsInvalidUTF8BeforeJSONExpansion` 在基线把 476 的预算扩为 478（无效字节被 JSON 替换为三字节字符），现拒绝无效 UTF‑8。五协议的响应在受限体积中解码；诊断需通过类型、字段与范围校验后才能写回未变的片段。

## 增量模块不变量与本轮反例（`03fba4a` / `f695ca6` 后复审）

- **数据库升级备份保留（反例已修复）**：隐式不变量是 `pruneUpgradeBackups` 保留最新 5 份升级备份且不删非备份文件。旧实现按文件名字符串倒序排序（`app_v%d_%s.db`），存在反例：`app_v10_20261207...` 在字典序上小于 `app_v9_20261205...`（`'1' < '9'`），导致最新 `v10` 备份反而最先被删。现由 `parseUpgradeBackup` 解析 `(timestamp, version, name)` 并按时间优先降序裁剪，`TestPruneUpgradeBackupsRetainsMultiDigitVersionCounterexample` 与 `TestPropertyPruneUpgradeBackupsRetainsNewestFive`（60 轮随机版本 0–249 与干扰文件）验证通过。
- **自然排序规范键与全 Unicode 数字证明**：`appendNaturalSortKey` 将数字段编码为 `0x01 || uint32-BE(sigLen) || sig || uint32-BE(leadingZeroes)`、文本段编码为 `0x02 || escape00(KeyFromString) || 0x00 0x00`（`0x00 -> 0x00 0x01` 逃逸）。该编码无前缀歧义且严格保序，因而 `bytes.Compare` 天然构成所有 UTF-8 字符串上的严格弱序。`TestDecimalDigitValueExhaustiveUnicode` 穷举全部 `1,114,112` 个 Unicode 码点验证数字识别与映射；`TestPropertyNaturalSortKeyMatchesReferenceAndStrictWeakOrder` 在 220 个样本（24,090 对与 2,000 组三元组）上验证与原逐对比较 100% 一致。
- **嵌套文件夹树双射与旧版时间戳恢复（两个反例已修复）**：旧版 `materialFolderTree` 仅从 `parent_id == ""` 出发，遇到孤立父引用或异常环路会静默丢弃活跃文件夹；现补扫未访问连通分量，在任意有向图上保持输出与唯一活跃文件夹一一对应（`TestPropertyMaterialFolderTreeBijectionAndOrder`，250 组含环/孤立节点的随机图）。旧版 `RestoreFolder` 将 `deleted_at` 扫入 `*time.Time` 后再以 `deleted_at IS ?` 回传 SQLite，驱动格式化为 `" +0000 UTC"` 导致旧版 `"YYYY-MM-DD HH:MM:SS"` / RFC3339 时间戳失配、子目录和素材漏恢复；现统一按 `CAST(deleted_at AS TEXT) IS ?` 精确匹配（`TestRestoreFolderHandlesLegacyTimestampFormats`）。
- **托管 FFmpeg 归档与 `media.Peaks` 边界（两个反例已修复）**：旧版 `ffmpegArchiveName` 对标准 `tar -czf ... .` 产生的 `./` 根条目返回错误，现通过共享 `normalizeArchiveEntry` 放行目录根 `.` / `./` 同时保持遍历路径拒绝（`TestFFmpegArchiveAcceptsDotSlashRootAndRejectsTraversal`、`TestPropertyFFmpegArchiveExtractionPathSafety`）。旧版 `media.Peaks` 在 `durationMs <= 0` 或 `buckets <= 0` 时产生负下标越界 panic，现前置校验并夹紧桶下标（`TestPropertyPeaksRejectsNonPositiveBoundsWithoutPanic`）。
- **前端复盘时间映射与虚拟行高度表**：旧版 `reviewTrackMediaTime` 在 `startMs` 为 `NaN` 或负数时返回 `NaN` 或负秒数，现统一夹紧为有限非负值（`frontend/tests/rules.test.mjs`）；`useVirtualRows` 在行键集合变更时同步清理已移除键的测量高度，避免长期切目录累积陈旧条目。
