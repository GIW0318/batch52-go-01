实时看板在整点后出现过两次结果错乱。第一次：水位已经推过十点，十点到十一点的窗格却还在接收事件，看板每隔几秒刷新出一个新数字，前端收到的是覆盖式更新，中间那次已经下发的结果没有撤回，运营截到的图和最终数字永远差一截；第二次：滑动窗口按三十分钟叠了一层，同一笔订单同时落进两个窗格，两个窗格的计数都算了它，可上游说事件标识只发了一次；还有一次调度器重启后水位归零，早该定型的窗格又全部复活，重放的事件把结果翻了一倍。请在模块 `gsb/batch52-go-data-analysis-05` 的 `watermark_pane_ledger.go` 中修正 `WatermarkPaneLedger`，包名 `task`，测试经 `gsb/batch52-go-data-analysis-05` 导入。

关键签名：

```go
NewWatermarkPaneLedger() *WatermarkPaneLedger
Open(spec WindowSpec) (WindowID, error)
Ingest(ev Event) ([]Emission, error)
Advance(watermark time.Time) ([]Emission, error)
Pending() []WindowID
Result(id WindowID) (Pane, bool)
Retract(id WindowID) error
Close(id WindowID) (Pane, error)
SetAllowedLateness(d time.Duration) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(payload []byte) error
```

行为要求：

1. `Open` 校验规格：类型未知、起止为零、结束不晚于开始、窗口长度非正都返回 `ErrInvalidWindowSpec`；滚动窗口的跨度必须等于长度且不能带滑动步长；滑动窗口的步长必须在零与长度之间且跨度是步长的整数倍。
2. 同时在途窗格数受 `MaxPanes` 硬顶约束，超限整份拒绝并返回 `ErrWindowLimit`，不能只建一部分；每次打开都分配唯一 ID，`Result` 对未知 ID 返回假。
3. `Ingest` 的事件时间为零返回 `ErrInvalidEvent`；没有任何窗格覆盖的时间戳直接忽略，既不算丢弃也不改变任何窗格。
4. 事件进入所有覆盖它的窗格：滚动窗格只有一个，滑动窗格可能同时命中多个，各窗格各自累加，不按事件标识去重。
5. 单个窗格的条目数受 `MaxEventsPerPane` 硬顶，任一目标窗格已满返回 `ErrPaneFull`，本次调用不得修改任何窗格。
6. 已定型的窗格不再接收事件，只把丢弃计数加一；未定型的窗格即使水位已经越过结束时间也继续接收，这属于允许迟到区间。
7. 允许迟到区间内到达的事件必须以撤回旧结果再加发新结果两条表达，不原地改写已经下发的结果，并计入迟到接收数。
8. 水位只能单调前进：回退的推进请求被忽略并计入回退计数，不报错也不触发任何窗格重算；与新水位相等的请求视为无变化。
9. `Advance` 把结束时间加上允许迟到后不晚于新水位的窗格定型，按开始时间逐条给出定型结果；尚未到期的窗格保持未定型，`Pending` 仍能看到。
10. `Close` 立即定型单个窗格并把关闭计数加一，重复关闭返回 `ErrPaneFinalized`，未知窗格返回 `ErrPaneNotFound`；`Retract` 只能撤回未定型窗格并把条目删除，对已定型窗格返回 `ErrPaneFinalized`。
11. `Pending` 先按开始时间再按 ID 升序列出未定型窗格；`SetAllowedLateness` 只接受非负值，否则返回 `ErrInvalidLateness`。
12. `Snapshot` 覆盖窗格状态、水位、允许迟到、ID 分配与全部计数，`Restore` 整份替换；载荷损坏或结构不合法返回 `ErrBadSnapshot`，且不得破坏当前现场。

硬约束：同一窗格的摄取与水位推进串行执行，读取统计不阻塞摄取；滑动窗口下每个窗格独立记账；在途窗格数与单窗格条目数都是硬上限；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发摄取与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-data-analysis-05`，包名 `task`。
