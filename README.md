# batch52-go-safety-other-02

值班表上连续三周都出现同一类返工：安全事件先在群里口头受理，等有人回去补登记时，分级、责任人和时限全凭记忆填，同一波扫描告警被重复上报的又拆成两条独立案件，复盘时说不清哪条引用属于哪次处置。上级要求把受理、分级、处置、复核、关闭这条链固化下来，并把时限和合并拆分规则写死。范围是 `gsb/batch52-go-safety-other-02` 的 `incident_case_ledger.go`，核心类型 `IncidentCaseLedger`，负责案件状态机、SLA 计时、引用归并拆分与时间线留痕。

公开接口：

```go
NewIncidentCaseLedger(cfg LedgerConfig) *IncidentCaseLedger
SetNow(now time.Time)
Open(tenant string, report Report) (Case, error)
Triage(caseID string, level Level, owner string) (Case, error)
Link(caseID, ref string, kind string) error
Merge(primary, secondary string) (Case, error)
Split(caseID string, refs []string) ([]Case, error)
Advance(caseID, stage string) (Case, error)
Pause(caseID, reason string) error
Resume(caseID string) (Case, error)
Due(now time.Time) ([]Case, error)
Timeline(caseID string) ([]Event, error)
Lookup(caseID string) (Case, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

故障与边界：

1. 租户为空返回 `ErrInvalidTenant`；来源指纹或标题为空返回 `ErrInvalidReport`；受理成功的案件处于 `accepted`，只有一条 `opened` 时间线，SLA 尚未起算。
2. 分级只接受 `low`、`medium`、`high`、`critical` 四档，其它取值或责任人为空返回 `ErrInvalidTriage`；分级成功后 `DueAt` 等于当前时刻加该档预算，当前时刻统一由 `SetNow` 注入；重复分级按阶段越界处理，返回 `StageError`，当前阶段为 `triaged`。
3. 状态只能按受理、分级、处置、复核、关闭推进；跳过阶段返回带当前阶段与目标阶段的 `StageError`；已关闭的案件再做任何推进返回 `ErrCaseClosed`；`Advance` 不接受直接推到 `triaged`，该阶段只能由 `Triage` 产生，否则返回 `ErrInvalidStage`。
4. 暂停只停 SLA 计时不改变阶段，恢复后按剩余额度继续而不是重新计时，不得重新起算一次完整预算。
5. `Link` 对空引用或空类型返回 `ErrInvalidRef`，同一案件重复挂同一引用返回 `ErrDuplicateRef`，引用按挂载顺序追加；已关闭案件不允许再挂引用。
6. 合并要求两个案件同租户且都未关闭，自合并返回 `ErrMergeSelf`，跨租户返回 `ErrTenantMismatch`，次要案件重复合并返回 `ErrAlreadyMerged`；合并后次要案件的全部引用与时间线归到主案件，并在次要案件上留一条指向主案件的记录。
7. 拆分只能拆出合并之后新增的引用，合并前的引用留在主案件，请求这类引用要返回 `ErrRefNotSplittable`；拆分返回两个案件，第一个是原案件，第二个是新案件，新案件带走被拆出的引用；空列表返回 `ErrInvalidSplit`，不存在的引用返回 `ErrUnknownRef`。
8. 同一来源指纹的重复上报并入已有案件并追加一条时间线，不新建案件。
9. `Pause` 的原因为空返回 `ErrInvalidReason`，重复暂停返回 `ErrAlreadyPaused`；未暂停时恢复返回 `ErrNotPaused`；两者都不改动阶段。
10. `Due` 只返回已分级、未关闭、未暂停且截止时刻不晚于入参时刻的案件，按截止时刻升序、同一时刻按编号升序。
11. 每租户案件数量受硬顶约束，超出返回 `ErrCaseQuota`，不得挤掉已有案件；其它租户不受影响。
12. `Snapshot` 覆盖案件、阶段、引用、合并指向、SLA 截止时刻与时间线，`Restore` 整份替换；载荷损坏返回 `ErrBadSnapshot`，且不得破坏当前可用状态。

硬约束：受理、分级、推进、合并与拆分共用同一临界区，同一案件并发推进只能有一个成功；快照必须原子读取，恢复要么全成要么全不成；案件数量与单次拆分的引用条数都受上限约束。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-safety-other-02`，包名 `task`，测试位于 `tests/test_incident_case_ledger_test.go`。
