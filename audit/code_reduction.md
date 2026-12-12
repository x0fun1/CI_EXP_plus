# 代码量与安全清理

使用 `node audit/sloc.cjs bf05e8f` 和 `node audit/sloc.cjs` 复数。统计 Git 生产源码（Go、`frontend/src` 的 TypeScript 和 Vue），只排空行，不把压缩格式当作删代码。测试单列。构建脚本和生成绑定不计入生产 SLOC。

| 非空行 | 原始基线 | 阶段 2 后 | 阶段 3 后 | 阶段 3 净变化 |
|---|---:|---:|---:|---:|
| Go 生产 | 7,406 | 7,748 | 7,736 | −12 |
| TypeScript + Vue | 2,525 | 2,583 | 2,565 | −18 |
| 生产合计 | 9,931 | 10,331 | 10,301 | −30 |
| Go 测试 | 2,652 | 4,117 | 4,118 | +1 |

- `deadcode ./...` 和 `staticcheck ./...` 通过（Go 1.26.11，`x/tools v0.49.0`、Staticcheck v0.8.2）。`go mod tidy` 没有改变 `go.mod/go.sum`。未把 Wails 运行时反射调用判断成死代码。
- 合并三套取消感知文件读取为 `internal/fileio.Reader`；配置、迁移回执、录音和 Markdown 统一复用同卷暂存、同步与重命名的 `WriteAtomic`。SHA-256、校验后提交和 no-replace 仍各按业务约束执行。
- 清除四项无引用的前端桥声明，三个字节格式器合为一个。无引用分析与前端严格检查见 [UI 可达性](ui_reachability.md)。在生产打包脚本移除无消费者的生成绑定及其临时目录。`options.App.Bind` 的运行时桥保留。构建不再报告生成器的 `Not found: time.Time`。
- 没有发现旧实时 ASR 队列或手动模型路径设置界面。保留升级时读取旧 AppData 与旧模型位置的兼容路径；这两者有实际迁移测试。保留复盘进程与事件。
- 清理批次后重新通过 `go test -race ./... -count=1`（service 25.032 s）、前端 6 项属性测试和 Windows Wails 构建（单次 20.94 s，程序 17,252,864 字节）。冷暖缓存不同，构建单次数据不用于性能倍数。

未达到约 50% 的净减目标。阶段 1、2 的安全检查与兼容能力增加了生产代码；阶段 3 从修复后的代码净减 30 个非空行，未删测试或已调用的功能。

阶段 4 完成后的统计为 Go 生产 8,239 行、TypeScript + Vue 2,852 行，合计 11,091 个非空行，比原始基线多 1,160 行（11.7%）；Go 测试为 4,610 行。音频复用、素材元数据缓存与虚拟滚动的取舍和验证见 [性能报告](perf_report.md)。发布口径的本地 Wails 构建生成 17,294,336 字节的 Windows 程序，以及便携 ZIP 和 NSIS 安装器；`-skipbindings` 由真实 WebView2 的存储、历史和模型调用补验。

## `03fba4a` / `f695ca6` 后本轮复审与清理

在合并嵌套素材库、托管 FFmpeg 下载、版本化备份与 HIG UI 改版后，本轮审计前生产非空行为 Go 9,468、TypeScript 687、Vue 3,178，合计 13,333 行（Go 测试 5,615 行）。

- 将 `asr_download.go` 与 `runtime_dependency.go` 重复的 HTTP 校验下载、SHA-256/长度校验、`os.Root` 原子解压和压缩包路径校验合并到 `internal/service/download_transfer.go`（`asr_download.go` 净减 70 行，`runtime_dependency.go` 净减 45 行，共享模块 124 行）。
- 将 `material_service.go` / `material_files.go` 中重复的递归子树 CTE 与活跃子项解绑 SQL 收敛为 `folderSubtreeCTE` 和 `detachActiveBelowFolders`。
- 将已无生产调用的原两两自然比较函数（`naturalMaterialNameCompare`、`compareNaturalNumbers`、`normalizeNaturalDigits`）迁出 `material_sort.go` 仅作测试对照基准，`deadcode ./...` 和 `staticcheck ./...` 均保持零告警。
- 本轮收尾后的精确统计为 Go 生产 9,683 行（62 文件）、TypeScript 694 行（8 文件）、Vue 3,178 行（13 文件），生产非空行合计 **13,555 行**（较复审前净增 222 行）；Go 测试 6,406 行（35 文件，净增 791 行）。净增来自反例修复与规范键排序引擎，**未达到删减 50% 代码量的目标**——在保留全套桌面功能（SQLite 迁移备份、双本地 ASR 引擎、五协议 LLM、FFmpeg 融合、嵌套素材库与回收站、五页 HIG 界面）与安全校验的前提下，无法在不删减功能或弱化安全边界的情况下削减一半源码。
