# 前端阶段 0 基线

测量对象：`bf05e8f` 的 Vue/Vite 生产构建。环境：Windows 11 10.0.26300、Intel Core i5‑12490F（12 个逻辑处理器）、Node 24.14.0、Playwright CLI 0.1.25、Edge 158.0.4370.61（无头，1280 × 880）。浏览器运行真实 Vue 页面；Wails 接口由 [合成数据夹具](ui_benchmark.cjs) 提供，所有文件名、文本、模型名、波形和音频均为合成，未连接应用数据库、LLM 或真实设备。

## 复测步骤

在仓库根目录打开两个 PowerShell 终端。前端依赖未安装时，先在 `frontend` 执行 `npm ci`。终端 A 编译生产资源并启动仅绑定回环地址的预览：

```powershell
Set-Location frontend
npm exec -- vite build --outDir ../output/playwright/ui-benchmark-dist
npm exec -- vite preview --outDir ../output/playwright/ui-benchmark-dist --host 127.0.0.1 --port 5192 --strictPort
```

终端 B：

```powershell
$fixture = (Resolve-Path audit/ui_benchmark.cjs).Path
$runDir = New-Item -ItemType Directory -Force output/playwright/ui-benchmark-phase0
Push-Location $runDir.FullName
try {
  npx --yes --package @playwright/cli@0.1.25 playwright-cli -s=ci-ui-audit open about:blank --browser=msedge
  $run = npx --yes --package @playwright/cli@0.1.25 playwright-cli -s=ci-ui-audit --json run-code --filename $fixture
  $out = ($run | Out-String | ConvertFrom-Json).result | ConvertFrom-Json
  if (-not $out.medians) { throw ($run | Out-String) }
  $out | ConvertTo-Json -Depth 9 | Set-Content -Encoding utf8 ui-benchmark.samples.json
} finally {
  npx --yes --package @playwright/cli@0.1.25 playwright-cli -s=ci-ui-audit close
  Pop-Location
}
```

需要同机同浏览器复测时，保留输入规模和窗口大小，并写入另一目录。没有 Edge 时可用 `--browser=chrome` 单独录一套基线。浏览器自动下载的 `ui-benchmark.trace.json` 也保存在运行目录，可在 Chromium DevTools 的 Performance 面板或 Perfetto 打开。`output/` 不应提交。

### 口径

- 预热一次，随后连续测量 5 次。第 7 次采集浏览器 Timeline Trace，不计入中位数。每次用全页导航重建样本；路由操作由真实按钮点击触发。
- 耗时从页面捕获点击开始，到首条目标内容可见后再等两个动画帧。Studio 还要求一个波形标记已挂载、峰值加载提示消失。这是可绘制的近似时间，包含浏览器帧等待，不能等同于 Wails 数据读取、首像素的精确时间或 Go 端端到端耗时。
- ASR 更新场景在已打开的复盘中投递 32 条独立浏览器任务，最后一条更新首行；测到该行可见后的第三个采样帧。这个场景测量 UI 对密集通知的承载，不代表真实推理速度或通知频率。
- DOM 元素数为 `main` 内实际挂载的元素，不含 WaveSurfer 的 Shadow DOM。JS 堆为帧采样完成后、显式 GC 后的 Chromium renderer 堆占用；包含夹具和框架，仅用于同机的相对对比。每项场景同时保存 CDP 主线程任务、Layout 与 Recalculate Style 指标和原始样本。

## 阶段 0 结果

| 场景 | 输入与挂载数 | 中位耗时 | `main` 元素 | GC 后 JS 堆 |
| --- | --- | ---: | ---: | ---: |
| 打开素材库 | 3,000 个素材和 80 个文件夹，全部挂载 | 614.1 ms | 84,957 | 40.7 MiB |
| 打开回收站 | 1,500 条，全部挂载 | 1,605.2 ms | 35,532 | 19.1 MiB |
| 打开双轨复盘 | 1,000 段，四分之一含 AI 诊断，全部挂载 | 475.2 ms | 47,512 | 27.2 MiB |
| 接收复盘更新 | 1,000 段页面接收 32 条独立通知 | 961.8 ms | 47,512 | 27.2 MiB |
| 打开练习室和波形 | 4,000 个峰值、480 个打点控件，全部挂载 | 245.5 ms | 2,950 | 11.7 MiB |

本次 Chromium trace 为 6.6 MB。素材库和复盘均会把所有条目挂载到文档，即使远超当前视窗。素材库 → 回收站同时拆卸大量卡片和建立新表格；该场景耗时含这两项成本。复盘每条更新会替换并排序整张列表，AI 诊断的计算属性也会重新遍历全列表。练习室在元数据完成、峰值就绪及编辑权限变化时可重复清空／重建全部区域；抽样帧偶尔恰逢重建，波形影子树节点数以 trace 追查为准。画布已经使用 4,000 个峰值的合成输入，台架不测 FFmpeg 生成时间。

## 阶段 1 验证线索

- [复盘的换轨请求](../frontend/src/pages/Review.vue#L170) 会在新点击时调用 `AbortController.abort()` 并暂停两条音轨；不过被取消请求的 `SourceURL`/`CompatibleSource` Promise 仍可能先后写 `sourceURL` 缓存。应以可控的 Promise 返回顺序复现并验证换轨后不会退回失效地址。
- [导入的新练习](../frontend/src/App.vue#L76) 等待 `CreateSession`，但 [已打开练习室的播放](../frontend/src/pages/Studio.vue#L216) 不检查 `importing`。要验证导入还在途时开始录音的顺序：当保存的新练习尝试进入 `openStudio` 时，可能被 `studioLocked` 拦下，造成导入已成功却静默留在旧练习。
- [预设打点触发](../frontend/src/pages/Studio.vue#L149) 从 RAF 和 `timeupdate` 检查，但 Space 与 `ended` 也是独立触发源。待构造播放器时钟已经越过最近打点、尚未刷新位置时的事件顺序，检验录制范围不会跨过应当先命中的边界。
- 实际录制前目前会同步离开 `playing` 并 `pause()`，保存期间会禁止重复触发。以上是阶段 1 的反例候选；本次渲染基线没有使用真实麦克风，不能由此证明两轨互斥或完整状态机合法。
