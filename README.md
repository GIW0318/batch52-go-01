周二早上，安全应急邮箱在十分钟内收到两封内容几乎相同的漏洞报告，值班同学各自建了案件，修复单里因此出现两条互不相干的记录；同一周，一个仍在禁披露窗口内的细节被客服转进外部群，报告人随后要求匿名，内部工单上却还带着他的邮箱。请在模块 `gsb/batch52-go-safety-other2-02` 的 `disclosure_intake_ledger.go` 中把 `DisclosureIntakeLedger` 的受理、归并与披露窗口理顺，包名 `task`，测试经模块路径导入。

关键签名：

```go
NewDisclosureIntakeLedger(cfg LedgerConfig) *DisclosureIntakeLedger
Intake(report Report) (Case, error)
Dedupe(assetID, defectType, fingerprint string) (Case, bool)
Triage(caseID, severity string, exploitable bool, at time.Time) (Case, error)
Embargo(caseID string, until time.Time, publicSummary string, at time.Time) (Case, error)
Link(caseID, fixTicket, verification string, at time.Time) (Case, error)
Notify(caseID, reporterID, channel, content string, at time.Time) (Notice, error)
PublicSummary(caseID string, at time.Time) (string, error)
AcceptRisk(caseID, reason, actor string, at time.Time) (Case, error)
Close(caseID, actor string, at time.Time) error
Sources(caseID string) []Source
Get(caseID string) (Case, bool)
SplitByVersion(caseID string, versions []string, at time.Time) ([]Case, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

需要修复的行为：

1. 受理必须带资产编号、缺陷类型、证据指纹与报告人标识；缺项分别返回 `ErrInvalidAsset`、`ErrInvalidDefect`、`ErrInvalidFingerprint`、`ErrInvalidReporter`，被拒报告不得占用案件编号。
2. 同一资产、同一缺陷类型、同一证据指纹的报告必须归并到同一案件；同一报告人重复提交幂等，只留一份来源，不同报告人各留来源并累加证据，不得新建并行案件。
3. 资产、缺陷类型或证据指纹任一不同都算新案件；归并关系要能从案件上查到，不得把旧来源迁走。
4. `Triage` 给出严重级与可利用性，并按档设置处理时限：critical 二十四小时、high 七十二小时、medium 七天、low 三十天；未知严重级返回 `ErrInvalidSeverity`。
5. 对不存在或已关闭的案件做 `Triage`、`Link`、`Embargo` 或 `Notify` 返回 `ErrCaseNotFound`，不得静默补建记录。
6. `Embargo` 记录禁披露截止时间与已批准摘要；截止前对外只能拿到该摘要，摘要为空返回 `ErrNoPublicSummary`，泄露材料单独标记，不得混入摘要。
7. 禁披露截止后仍以已批准摘要为准，不得因为窗口结束就自动公开未审材料；案件关闭不解除已经承诺的披露限制。
8. `Link` 记录修复单与验证结果；验证通过案件转 fixed，验证失败或待验证保持 triaged，最后一次验证结论为准。
9. 关闭案件必须有验证通过的修复记录或明确的风险接受记录，两者都没有返回 `ErrCloseRequiresProof`；风险接受要写原因与批准人。
10. 已关闭案件再次关闭返回 `ErrCaseClosed`，不得改写关闭时间与验证结论。
11. 报告人要求匿名时，内部通知与修复单不得出现其标识，但受理记录仍要保留可追责的来源。
12. 归并后发现同一缺陷影响不同版本时，要拆成子案件并保留原归并链，不能把子案件直接改挂到别的案件。

快照要覆盖案件状态、来源、归并关系、禁披露时限与通知；`Restore` 整份替换，损坏载荷返回 `ErrBadSnapshot` 且不得破坏当前可用状态。

硬约束：同一指纹的并发受理只能产生一个案件，来源与证据计数不得丢；`Triage`、`Link`、`Embargo`、`Notify` 与 `Close` 共用同一临界区，读方不得看到半更新状态；单案件来源数、证据条数与禁披露窗口都是硬上限；快照必须原子读取，恢复要么全成要么全不成；进程重启后从快照恢复，案件状态、归并关系与通知记录必须与中断前一致。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发受理与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
