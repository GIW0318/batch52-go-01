凌晨两点，监控把同一批异常登录上报了四次，值班同学分别定级，报表里于是出现四条事件，两个租户的数据还被混在一起统计；另一个只写了疑似泄露、没填数据分级的工单被按最低档处理，直到早上才发现涉及受限数据。请在模块 `gsb/batch52-go-safety-other2-05` 的 `incident_severity_arbiter.go` 中把 `IncidentSeverityArbiter` 的定级、合并与升级补齐，包名 `task`，测试经模块路径导入。

关键签名：

```go
NewIncidentSeverityArbiter(cfg ArbiterConfig) *IncidentSeverityArbiter
Declare(req IncidentRequest) (Incident, error)
Score(incidentID string) (ScoreResult, error)
SetImpact(incidentID string, assets []AssetImpact, at time.Time) (Incident, error)
Merge(primaryID, duplicateID string, at time.Time) (Incident, error)
Escalate(incidentID string, at time.Time) (Escalation, error)
Acknowledge(incidentID, responder string, at time.Time) (Incident, error)
Downgrade(incidentID string, level int, reviewer, note string, at time.Time) (Incident, error)
Close(incidentID, actor, disposition, retrospective string, at time.Time) error
Get(incidentID string) (Incident, bool)
TimelineFor(incidentID string) []TimelineEntry
Snapshot() ([]byte, error)
Restore(data []byte) error
```

需要修复的行为：

1. `Declare` 必须给事件类型、根因和受影响资产；缺项分别返回 `ErrInvalidType`、`ErrInvalidRootCause`、`ErrMissingAssets`；未给数据分级时按 restricted 暂定并标注待确认，不能按最低档处理。
2. 未知数据分级返回 `ErrInvalidDataClass`，不得静默降级或改用默认值。
3. `Score` 按数据分级、资产数量与可利用性加权：public 计零、internal 计十、confidential 计二十五、restricted 计四十；每资产四分、关键资产额外五分，资产分封顶三十；可利用再加二十；总分映射 Sev1 至 Sev4。
4. 每个档位有响应时限：Sev1 十五分钟、Sev2 一小时、Sev3 四小时、Sev4 二十四小时；`Declare` 后立即按当前档位设定确认截止时间。
5. 同一根因的重复上报只能合并到主事件，合并后严重级取最高而不是平均，来源全部保留，重复事件标记为已合并并记录主事件编号。
6. 根因不同、事件已关闭或重复事件已合并时，`Merge` 返回 `ErrMergeInvalid` 或 `ErrAlreadyMerged`，不得强行合并。
7. 资产数量或数据分级上升导致档位提高时，必须立即重算并设定新的响应时限，不能等下一次巡检。
8. 影响面下降只能进入待复核，档位保持不变，必须由复核人写明结论后才能降档；缺复核人返回 `ErrDowngradeReview`。
9. 每个档位超时未确认自动升级一级，最多自动升级两级；已确认或已关闭事件不再自动升级，超过上限返回 `ErrEscalationLimit`。
10. 影响面在调查中扩大到另一租户时，必须拆出关联事件并共享时间线，不能把两个租户合在一个事件里统计。
11. 关闭事件前必须有处置记录与复盘结论，缺任一项返回 `ErrCloseRequiresProof`；已关闭事件再次关闭返回 `ErrIncidentClosed`。
12. 快照覆盖事件树、评分依据、合并关系、时间线与各档截止时间；`Restore` 整份替换，损坏载荷返回 `ErrBadSnapshot` 且不得破坏当前可用状态。

硬约束：`Declare`、`Merge`、`Escalate`、`Acknowledge` 与 `Close` 共用同一临界区，同一根因并发合并只能有一个成功；超时升级必须幂等，重复扫描不得把同一档位重复升级；事件数、合并链与时间线长度都有硬上限，不能靠无限追加绕过；快照必须原子读取，恢复要么全成要么全不成；进程重启后从快照恢复，事件树、评分依据与截止时间必须与中断前一致。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发合并、超时升级与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
