周四早上，竞品监控把一个只改了页脚版权年份的页面报成十几处变更，值班同学按告警逐个复核，发现全是广告位轮播和访问计数在跳动；与此同时，一个真正下架的促销区块没有产生任何告警，等人工发现时已经晚了两天。请在模块 `gsb/batch52-go-data-crawl2-03` 的 `page_change_detector.go` 中补全 `PageChangeDetector`，包名 `task`，测试经 `gsb/batch52-go-data-crawl2-03` 导入。

关键签名：

```go
NewPageChangeDetector(cfg Config) *PageChangeDetector
SetNow(now time.Time)
AddTarget(id string, target Target) error
SetNoise(id string, selectors []string) error
Ingest(id string, doc Document, at time.Time) (Diff, error)
Fingerprint(doc Document) (Hash, error)
Changes(id string, since time.Time) ([]Diff, error)
SetInterval(id string, d time.Duration) error
Backoff(id string, outcome Outcome) error
Ack(id string, version Hash) error
NextRun(id string) (time.Time, error)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `AddTarget` 要求目标编号与地址非空白，否则返回 `ErrInvalidTarget`；重复编号返回 `ErrTargetExists`，超过 `MaxTargets` 返回 `ErrTargetLimit`；未给间隔时采用 `DefaultInterval`。
2. `SetInterval` 只接受正数，否则返回 `ErrInvalidInterval`，新间隔立即生效；每次入库后 `NextRun` 等于入库时刻加当前间隔，`NextRun` 与 `Ingest` 遇到未登记目标都返回 `ErrUnknownTarget`。
3. 首次 `Ingest` 只建立基线，不产生块级差异，但必须返回该目标的版本号；之后每次抓取按块键比对并返回本次的待确认差异。
4. 归一化要剔除脚本、样式与注释，折叠连续空白，标签属性只保留 `class`、`href`、`id`、`src`、`title`、`alt` 并按名称排序；形如 `data-ts` 的动态属性、标准时间戳文本与“访问次数”一类的计数文本都必须中和，仅这些值变化时指纹不变、不产生变更。
5. `SetNoise` 遇到未登记目标返回 `ErrUnknownTarget`；选择器命中的块在比对前整块剔除，剔除后为空的抓取不产生变更；噪声块自身怎么变都不允许出现在差异里。
6. 块级差异分新增、删除与修改三种，新增只填后置指纹、删除只填前置指纹；单次差异的块数受 `MaxDiffBlocks` 限制，超出的块数累加到 `Stats().Skipped`。
7. 同一个块在一次抓取里既消失又以新内容出现时，必须合并成一条修改，不能拆成一条删除加一条新增。
8. 未确认的变更再次被同一块的变化命中时，只更新末版本与末次时间，不新增事件；`Ack` 按版本号确认后 `Changes` 不再返回，`Changes` 只返回未确认且末次时间不早于 since 的差异。
9. `Ack` 的版本号必须对应当前待确认差异，否则返回 `ErrUnknownVersion`；确认动作不得影响已建立的块基线。
10. 抓取失败按 `BackoffBase` 起指数退避并以 `BackoffMax` 封顶，成功一次后回落到基线间隔且不得低于基线；`NextRun` 必须反映下一次计划时刻。
11. `MaxTargets`、每目标历史版本数、`MaxDiffBlocks` 与 `MaxNoiseSelectors` 都是硬上限，历史版本超限时丢弃最旧版本，但不得丢弃待确认差异；`Stats` 的 `Targets`、`Versions`、`Pending`、`Backoffs` 分别给出目标数、已入库版本数、待确认差异数与退避目标数。
12. `Snapshot` 覆盖目标登记、噪声选择器、间隔、块指纹、待确认差异的首末时间与退避状态；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前状态。

硬约束：抓取入库、确认、退避调整与快照共用同一临界区，同一目标的并发抓取必须串行化并保持版本单调；历史版本与差异块数是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发抓取与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
