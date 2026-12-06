# 阶段 3：前端引用核对

以 `frontend/src/main.ts` 为入口，使用 TypeScript AST 沿相对导入检查 TypeScript 和 Vue 的 `script setup`。15 个模块均可达；`vue-tsc` 额外核查脚本与模板的未使用声明。没有页面、控件、属性测试或已有交互被移除。

手写桥只列出前端实际调用的接口。`SessionService.GetSession`、`ConfigService.GetPromptTemplate`、`MaterialService.AutoCleanExpiredTrash` 在前端没有调用，已去掉这三条声明；Go 内部仍会调用它们。`window.runtime.BrowserOpenURL` 没有前端调用，移除其旧声明。`src`、测试和入口配置不存在对 `wailsjs` 的导入；TypeScript 不再包含生成绑定声明。应用继续使用 `window.go.service` 和 `window.runtime`。

素材界面、设置和 ASR 下载进度共用一个字节格式化函数。保留原有单位、四舍五入至一位小数规则，以及存储路径页的小字节数字分组行为。

| 仅统计 `frontend/src` | 阶段前文件数 | 阶段前物理行 / 非空行 | 阶段后物理行 / 非空行 |
| --- | ---: | ---: | ---: |
| TypeScript | 6 | 522 / 473 | 527 / 476 |
| Vue SFC | 9 | 2,284 / 2,110 | 2,260 / 2,089 |
| 合计 | 15 | 2,806 / 2,583 | 2,787 / 2,565 |

阶段净减 19 个物理行、18 个非空行，未将测试、生成绑定目录或格式调整计入减量。检查命令（在 `frontend/` 运行）：

```powershell
npm exec -- vue-tsc --noEmit --noUnusedLocals --noUnusedParameters
npm test
npm run build
```
