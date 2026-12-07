# 交传练习界面升级

## 目标与现状审计

平台为 Wails v2 桌面 WebView（Vue 3 / Tailwind），面向需要反复听原文、录译文、逐段复盘的译员。核心任务是让听译交替的状态、片段边界与播放位置始终清楚。保持原生窗口与真实业务服务，视觉设计不替代录音或后台进度。

现状：已有五个主页面、双主题变量、全局焦点环、统一 Lucide 图标和减少动画的基础。需要改进的是系统字体优先级、语义颜色收口、页面工具栏秩序、下载状态一致性、模态命名，以及内容阅读宽度。阶段 0 的随段播放条与定位逻辑已先完成，真实 Edge 合成媒体夹具 7/7 及状态竞态夹具 3/3 通过。

## 改造前的紧凑计划

颜色采用低饱和蓝强调，卡片为实体面。下表均为实际 sRGB 十六进制及 WCAG 相对亮度比；浅色内容面为 `#FFFFFF`，深色为 `#202530`。

| 角色 | 浅色 | 深色 | 浅 / 深对比度 |
| --- | --- | --- | --- |
| 内容面 | `#FFFFFF` | `#202530` | 背景 |
| 主要文字 | `#1D2433` | `#F0F2F7` | 15.53 / 13.70 |
| 次要文字 | `#535F73` | `#B7C0D0` | 6.46 / 8.38 |
| 辅助文字 | `#617086` | `#A1AEC2` | 5.04 / 6.83 |
| 交互文字 | `#1F5ECF` | `#9AB9FF` | 5.90 / 7.86 |
| 录音与破坏动作文字 | `#BA3039` | `#FFABB2` | 5.88 / 8.56 |

窗口、侧栏、内容与浮层分别使用 `--bg-window`、`--bg-sidebar`、`--bg-surface`、`--bg-elevated`。成功和警告采用独立语义色。主按钮统一 `#245FCC` 配白字（5.86:1）。分隔线不兼作文字色。逐项实测还需检查带状态底色的实际混合背景。

字体使用 `-apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Segoe UI", "Microsoft YaHei", sans-serif`。五级角色为页面标题 26–28px/600、区块标题 17px/600、正文 14px/400、辅助 13px/400、元数据 12px/500。数据与时间使用系统等宽字体和 tabular-nums。复盘正文行高 1.8，限定阅读宽度。

布局随可用宽度切换：常规侧栏保留文字；紧凑侧栏收敛为带名称的图标；页面操作可换行，练习室主状态始终在声波旁。

```text
常规窗口
┌──────────┬─────────────────────────────────────┐
│ 工作台    │ 统一工具栏 · 当前素材                │
│ 素材库    ├─────────────────────────────────────┤
│ 练习室    │ 标题                    上下文动作   │
│ 复盘      │ ┌─────────────────┬───────────────┐ │
│           │ │ 原声波形 · 打点  │ 听原文/录译文 │ │
│           │ │ 即时定位进度条  │ 电平 · 计时器 │ │
│ 设置/外观 │ └─────────────────┴───────────────┘ │
└──────────┴─────────────────────────────────────┘
紧凑窗口
┌────┬──────────────────────────┐
│图标│ 工具栏与可换行操作       │
│    │ 波形 · 打点 · 进度       │
│    │ 听原文/录译文 · 计时器   │
│设置│ 主动作及快捷键           │
└────┴──────────────────────────┘
```

唯一标志元素是练习室双态声波控制台：波形说明正在听哪里，红点、实时电平和计时器说明麦克风是否正在采集。其余页面保持安静的桌面工具层级。动画只用于状态变化、录音脉冲和批量栏出现，定位滑块不加延时过渡。

计划自检：声波、打点和听译切换来自交传工作本身；不添加仪表盘大数字、渐变主视觉或装饰编号。移除导入区渐变，让视觉重点留给实际练习。WebView 的透明效果仅近似材质，不能称为系统原生 Liquid Glass。只允许侧栏、工具栏、底部批量栏使用；无原生透明度偏好接口的 WebView 默认实体，并提供手动关闭入口。用户明确要求主题切换，保留开关，同时补充跟随系统。

## 已读取的指南与落地依据

使用本机 `C:/Users/Administrator/.codex/skills/magpie-skills/.skills/apple-design/SKILL.md`，按 Improvement Mode 先审计后实施。根代理和并行代理已分批阅读附件所列文档。Skill 没有 `audio.md`，对应官方页面为 `playing-audio.md`。

- `accessibility.md › Vision / Mobility / Cognitive`、`typography.md › Ensuring legibility / Supporting Dynamic Type`：正文最低 4.5:1、图标命名、键盘路径、放大后布局、动作不依赖动画。
- `color.md › Best practices / Inclusive color / System colors`、`dark-mode.md › Dark Mode colors`：颜色按角色、双模式、对比度、高对比偏好。
- `layout.md › Visual hierarchy / Adaptability`、`designing-for-macos.md › Best practices`、`cross-platform.md › Vocabulary`：系统字体和桌面输入习惯用 CSS/ARIA 实现；布局随窗口而非设备型号变化。
- `materials.md › Liquid Glass`、`liquid-glass.md › Where the material belongs / Cross-platform translation`、`motion.md › Providing feedback`：内容无玻璃、不叠加、透明度与运动降级、滑块即时跟随。
- `sidebars.md › Best practices`、`toolbars.md › Actions / Item groupings`、`split-views.md › Best practices`：稳定导航、常用动作分组、位置一致。
- `buttons.md › Role / Content`、`alerts.md › Content / Buttons`、`sheets.md › Best practices`：明确动词、红色破坏动作、安全默认焦点与取消出口。
- `lists-and-tables.md › Content`、`drag-and-drop.md › Best practices / Accepting drops`：清楚层级、排序命名、拖动高亮与可键盘执行的移动操作。
- `progress-indicators.md › Best practices`、`settings.md › General settings`：使用真实进度和分组设置，共用下载视觉，保留取消。
- `playing-audio.md › Best practices`、`generative-ai.md › Transparency / Privacy / Outputs`、`writing.md`：音频状态可见、AI 来源及发送内容明确、错误能给出下一步。
- `design-principles.md › Agency / Simplicity / Craft / Delight`：保留可恢复操作、克制信息层级、一个与产品相关的视觉焦点。

## 验收记录

验收日期：2026-12-07（Asia/Shanghai）。阶段 0 验证通过后才加载 Apple Design Skill 并实施视觉升级。

### 最终实现

- 复盘页只在当前选中片段内显示播放条，区分原文与译文，支持暂停、拖动与到片段末尾后的重播。原文位置映射在该段时间戳内；译文位置使用录音自身时长。练习室支持播放中的进度与波形拖动，回拉后重新计算下一打点；录音期间锁定原文定位，已有录音边界仍受保护。
- 颜色由 Light / Dark 语义 Token 管理，采用系统字体。最终字号角色在初始计划基础上提高了辅助说明与元数据下限：页面标题 24–28px、区块标题 17px、正文 14px（复盘 15px）、辅助说明与元数据 14px，使用字重、行高与颜色区分层级。时间、下载速度、大小和剩余天数使用等宽数字。
- 最终浅色辅助文字调整为 `#606F84`，并把对比度检查扩展到 hover / subtle 基底；下表的最低值取全部六种基底，区别于初始计划只在内容面上的比值。
- 五个主页面使用统一导航与工具栏；素材库区分文件夹和素材、保留拖放高亮、加入底部批量操作栏与可键盘操作的移动对话框。素材库工具栏按可用高度限高，面包屑保持可见，主滚动区为键盘焦点预留实际工具栏高度。虚拟卡片按内容区实测宽度分列，并随字号调整行高。
- 练习室以双态声波控制台为视觉焦点，播放、准备录音、录音与保存状态可辨；复盘限制正文行宽，AI 报告使用语义标签和细色条，并说明文本发送范围、联网条件与模型建议的局限。
- 设置使用分组布局，ASR 与 FFmpeg 共用 `DownloadStatus.vue` 的状态、进度和动作呈现；新增外观设置，支持跟随系统、浅色、深色及减少透明效果。模糊仅用于导航、窗口工具栏和浮动批量栏；内容卡片保持实体背景。系统减少运动、减少透明度及高对比偏好均有 CSS 降级。
- 危险操作使用明确的红色动作按钮与安全默认焦点。素材库确认框的 Esc、初始 Enter 和显式确认均已检查，显式确认只调用一次删除接口。设置和素材库对话框关闭后恢复合理焦点，导出菜单支持 Esc、失焦和点击外部关闭。

### 已通过的检查

| 检查 | 结果与范围 |
| --- | --- |
| `npm --prefix frontend test` | 8/8，含打点、拖放、保留期限、片段排序和播放位置映射属性 |
| `ui_playback_regression.cjs` | 7/7，真实鼠标拖动原文/译文滑块与波形、播放条跟随、片段重播、回拉命中打点、录音态锁定、既有边界和新增打点不改起点 |
| `ui_state_regression.cjs` | 3/3，异步原文地址竞态、导入时阻止旧录音、Space 不越过预设打点 |
| `ui_hig_regression.cjs` | 6/6，空状态、外观选项、排序与移动、批量栏与删除确认、回收站、设置和图标命名；初始 Enter 可安全取消，显式确认删除恰好一次 |
| `ui_hig_visual.cjs` | 82 项布局、明暗与键盘检查通过，覆盖五个主页面、六个设置分类和所有现有模态类型；420/680/1024/1280px 场景没有页面级横向溢出 |
| `ui_hig_zoom.cjs` | 4/4，420/680px × 24/32px 根字号；双向 Tab 无面包屑遮挡，卡片与批量栏无横向溢出，虚拟行容纳实际内容，工具栏不超过可用高度 40% |
| `ui_scroll_regression.cjs` | 大列表拖入文件夹、指定第 420 个素材拖回根目录、恢复第 470 条回收站素材、播放第 240 段、长报告展开与重挂载、调整窗口及波形缓存复用全部通过 |
| `node audit/ui_contrast.cjs` | 语义文字在六种实体基底上最低浅色 4.55:1、深色 5.57:1；状态徽章最低 4.88:1 / 6.58:1；实心动作文字最低 5.86:1；原文波形 3.12:1 / 5.26:1 |
| `go test -race ./...`、`go vet ./...` | 全部项目包通过，包含真实本地媒体 Range/206 与录音、导出服务回归 |
| `npm --prefix frontend run build` | 最终源码的 `vue-tsc --noEmit` 和 Vite 生产构建通过 |
| `wails build -platform windows/amd64 -skipbindings -o CITrainer-ui-upgrade.exe` | 最终 Windows 生产构建通过，Devtools 关闭，耗时 13.227s，EXE 为 18,848,256 字节；相邻目录保留运行所需的 Sherpa / ONNX DLL |
| `audit/wails-smoke.ps1` | 隔离数据目录的原生 WebView2 已成功调用真实存储、练习历史与 ASR 模型绑定；没有使用生成绑定文件 |

浏览器验收使用实际 Edge、HTMLMediaElement、WaveSurfer、AudioWorklet 和原生指针/键盘事件；Wails 服务数据与媒体为隔离的合成夹具，不读取用户素材，也不打开实体麦克风。浏览器截图及详细本地日志位于 `output/playwright/hig-upgrade/`。原生 IPC 另由上表 WebView2 冒烟验证，不能把浏览器夹具当成全部原生应用交互的证明。macOS 窗口、系统材质和平台字体需要在 macOS 上另行实测。

### 复现方式与夹具修正说明

先运行前端生产构建，再从 `frontend` 目录使用 `vite preview --host 127.0.0.1 --port 5192 --strictPort` 服务当前 `frontend/dist`。不要使用旧审计目录 `output/playwright/ui-benchmark-dist` 的缓存资产。使用 Playwright CLI 的 `run-code --filename` 执行上述浏览器夹具；`ui_hig_visual.cjs` 和放大字号夹具需要先在同一隔离浏览器中执行 `ui_hig_regression.cjs` 来安装合成服务。

拖拽夹具保留精确的素材 ID 断言。对于已可见的 sticky 面包屑目标，改用真实 `mouse.down / move / up` 路径：Playwright `dragTo()` 会在按下鼠标后自动滚动目标，导致浏览器在 `dragstart` 前把另一个源卡片滚到指针下方。诊断记录确认了这个自动化副作用，未放宽实际业务移动断言。长复盘报告的展开检查则先滚动到相邻行边界，确保两行都在虚拟窗口内，再检查两者不重叠。

放大字号检查真实复现并修复了两处问题：内部滚动后的按钮被固定面包屑遮挡，以及两个随 rem 放大的纯图标按钮撑出素材卡片。工具栏现根据面包屑实高设置内部滚动留白并校正焦点；卡片图标点击区保持 36px，底部动作允许换行。夹具则先滚动实际主视口再定位第二虚拟行，避免尝试点击尚在虚拟窗口之外的卸载节点。最终复审删去了重复的全局播放条与两套独立下载卡片结构，保留声波控制台作为唯一视觉焦点；其余页面没有额外装饰性主视觉。

Go 工具的临时构建目录应放在 Go 扫描会忽略的点号目录（本机使用 `output/audit-work/.go-temp`）。一次被中断的旧构建在普通临时目录中留下 cgo 生成包，已核对绝对路径后仅清理该构建产物，并在隔离临时目录中重新通过全部检查。
