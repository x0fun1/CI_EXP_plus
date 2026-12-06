# 阶段 1：练习与复盘的前端不变量

| 不变量 | 基线反例 | 约束与修复后的结果 |
| --- | --- | --- |
| 当前回听请求独占原声地址与播放视图：只有 `active && request === mediaRequest && !request.signal.aborted` 可以设置已载入的原声地址或提交播放状态。 | 第 1 段的 `SourceURL` 被延迟。第 2 段先返回不可解码的原声，再成功加载预览。随后第 1 段的旧响应覆盖缓存，第 3 段播放导致第 2 次预览转换。 | [复盘](../frontend/src/pages/Review.vue#L170) 在每个相关异步边界验证请求身份，只有加载成功的当前原声能够更新缓存。同一反例现在有两次地址查询、仅一次预览转换。 |
| `importing ⇒ !editable ∧ !finish`：导入未完成时，原练习不能开始或结束，避免占用锁让已创建的新会话无法进入。 | 挂起新素材的 `CreateSession`；旧会话仍能播放、按 Space 后进入录音。导入返回时旧会话占用锁，新会话未打开。 | [练习室的编辑权限](../frontend/src/pages/Studio.vue#L32) 与结束练习同时检查导入状态。旧练习的麦克风打开次数为 0，导入返回后进入新练习。 |
| `start < end ≤ duration`；预设模式若下一个打点为 `cue > start`，则 `end ≤ cue`。切入录音前必须离开 `playing` 并暂停原声。 | 浏览器读取时间更新到 1.4 秒。在同一浏览器任务中按 Space，早于 RAF 检查 1 秒打点，最终保存 `[0,1400]`。 | [练习室的录制入口](../frontend/src/pages/Studio.vue#L237) 取请求时间、总时长和下一个打点的最小值。同一输入保存 `[0,1000]`。测试通过真实 AudioWorklet 采样，验证录制及保存时原声均暂停，写入的数据含 PCM。 |

反例首次执行时，三个检查都失败；修复后，三个检查全部通过。反例使用合成 WAV、浏览器生成的静音麦克风流和可控制完成顺序的 Wails 接口 Promise，不访问用户设备或真实练习记录。它验证指定浏览器事件顺序，不把该结果外推为所有平台的麦克风权限、系统唤醒或设备拔插行为。

更多变体（边界打点、拖拽目标、回收站期限和双轨文稿）由[阶段 2 的属性测试](ui_properties.md)验证。

使用 [前端基线](ui_baseline.md) 的编译与预览命令启动生产构建，再从 `output/playwright/` 中运行下列命令（将夹具路径换为实际仓库路径）。在基线和修复版上各编译后运行，使用独立浏览器会话。

```powershell
$fixture = (Resolve-Path ../../audit/ui_state_regression.cjs).Path
npx --yes --package @playwright/cli@0.1.25 playwright-cli -s=ci-ui-invariant open about:blank --browser=msedge
try {
  $run = npx --yes --package @playwright/cli@0.1.25 playwright-cli -s=ci-ui-invariant --json run-code --filename $fixture
  $result = ($run | Out-String | ConvertFrom-Json).result | ConvertFrom-Json
  $result | ConvertTo-Json -Depth 7
  if (-not $result.passed) { throw '前端状态不变量检查失败' }
} finally {
  npx --yes --package @playwright/cli@0.1.25 playwright-cli -s=ci-ui-invariant close
}
```
