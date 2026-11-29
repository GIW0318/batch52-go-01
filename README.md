# batch52-go-infra-sre-04 / status_rollup_evaluator

模块路径：`gsb/batch52-go-infra-sre-04`
包名：`task`
实现文件：`status_rollup_evaluator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre-04` 导入实现）

## 题面

周三下午的状态页事故复盘会上，监控负责人展示了两张截图：数据库主库已经中断十一分钟，对外状态页还挂着绿色，因为聚合服务只看每个组件自己上报的信号，从不沿依赖关系往上问一句；另一张更离谱，缓存集群在维护窗口里，状态页把它标成红色，顺带把上面两个业务服务也拖成红色，而那段时间缓存本来就不接流量。开发和运维还各提出一个老问题：某个依赖只是可选的降级路径，它中断时上游不该跟着报警；单次采集抖动会把状态在两档之间来回翻，值班同学一晚上收到几十条变更。修复落在模块 gsb/batch52-go-infra-sre-04 的 status_rollup_evaluator.go，包名为 task，类型 StatusRollupEvaluator，测试经 gsb/batch52-go-infra-sre-04 导入。

关键方法签名保持如下：

NewStatusRollupEvaluator(maxComponents int, p Policy) *StatusRollupEvaluator
SetNow(now time.Time)
AddComponent(c Component) error
AddEdge(from, to string) error
Report(component string, signal Signal, at time.Time) error
StatusOf(component string) (Status, error)
Evaluate(at time.Time) (Status, error)
SetPolicy(p Policy) error
Maintenance(component string, until time.Time) error
Cycle() ([]string, bool)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 组件标识去空白后为空返回 ErrInvalidComponent，重复登记返回 ErrDuplicateComponent，组件数超过上限返回 ErrComponentLimit。
2. 依赖边两端都必须已登记，否则返回 ErrUnknownComponent；重复声明同一条边返回 ErrDuplicateEdge；自依赖或成环的边返回 ErrCycle，且不得留在图里。
3. 可选依赖通过组件声明里的可选列表标注，登记边时据此判定；依赖边总数受上限约束，超出返回 ErrEdgeLimit。
4. 信号等级只接受正常、降级、中断三档，其他等级（含维护与未知）返回 ErrInvalidSignal；信号时刻为空同样返回 ErrInvalidSignal，被拒信号不计数。
5. 组件状态取自身信号与必选下游依赖状态中最差的一档；可选依赖不参与汇总，即使它中断也不影响上游。
6. 信号超过保鲜期按未知处理，未知在汇总里按降级计入，但不覆盖维护状态。
7. 处于维护窗口的组件对外固定为维护状态，窗口结束后恢复按信号判定；维护不向上游传播降级。
8. 状态迁移需要连续达到阈值次数，或候选状态持续达到设定时长；单次抖动只进入抖动计数，不改变对外状态。
9. StatusOf 返回组件自身已经对外发布的状态；Evaluate 按依赖顺序汇总并返回整体最差状态，未上报过信号的组件按正常计。
10. SetPolicy 对负的阈值次数、持续时长与保鲜期返回 ErrInvalidPolicy；Maintenance 对未知组件返回 ErrUnknownComponent，截止时刻为空返回 ErrInvalidMaintenance。
11. Cycle 在图无环时返回空路径与假；Stats 汇总组件数、依赖边数、上报数、迁移数与抖动数，迁移数按对外状态每变化一次计一。
12. Snapshot 保存组件、可选依赖、依赖边、信号、已发布状态、维护窗口、策略与计数，Restore 整份替换，载荷损坏返回 ErrBadSnapshot 且不得破坏当前状态。

硬性约束：上报与评估并发时，评估只能看到某一次上报之前或之后的完整图景，不能读到一半新一半旧的依赖状态；快照必须原子读取，恢复要么全成要么全不成，重启后已发布状态、维护窗口与策略都要还在；组件数、依赖边数、连续阈值与保鲜期都是硬边界，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
