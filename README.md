一次职务侵占案的庭前会议上，辩方指出证据从扣押到送检中间有两个小时没有任何移交记录；同一周，另一份只读封存的硬盘在复核时摘要对不上，管理员却拿存储容器的校验值解释说文件没动。请在模块 `gsb/batch52-go-safety-other2-03` 的 `evidence_custody_ledger.go` 中把 `EvidenceCustodyLedger` 的采集、封存、移交与借出归还补齐，包名 `task`，测试经模块路径导入。

关键签名：

```go
NewEvidenceCustodyLedger(cfg CustodyConfig) *EvidenceCustodyLedger
Acquire(req Acquisition) (Evidence, error)
Seal(evidenceID, sealDigest, location string, at time.Time) (Evidence, error)
Transfer(evidenceID, from, to string, at time.Time) (Transfer, error)
ConfirmTransfer(transferID, holder string, at time.Time) (Transfer, error)
RejectTransfer(transferID, holder, reason string, at time.Time) error
Verify(evidenceID string, content []byte) (VerifyResult, error)
Release(evidenceID, holder, purpose string, at, dueAt time.Time) (Loan, error)
Return(evidenceID, holder string, at time.Time) (Evidence, error)
Overdue(now time.Time) []Evidence
Destroy(evidenceID, actor string, at time.Time) (Destruction, error)
Get(evidenceID string) (Evidence, bool)
Chain(evidenceID string) []CustodyEvent
PendingTransfers() []Transfer
ReportUnregisteredTransfer(evidenceID, note string, at time.Time) error
Snapshot() ([]byte, error)
Restore(data []byte) error
```

需要修复的行为：

1. `Acquire` 必须给出来源、采集人、采集时间与内容；缺项分别返回 `ErrInvalidSource`、`ErrInvalidCollector`、`ErrEmptyEvidence`；生成证据编号，记录内容摘要，保管人初始为采集人，保留期从采集时刻起算。
2. `Seal` 只能在已采集状态执行，要求封条摘要与存储位置非空；重复封存返回 `ErrInvalidState`，封存不得改写内容摘要。
3. 每次采集、封存、移交申请与移交确认都要追加保管事件，事件带操作人、时间与摘要，链上时间不得倒退。
4. `Transfer` 只能由当前保管人发起，接收方非空且不能与交出方相同；已有待确认移交时再发起返回 `ErrTransferPending`。
5. 移交必须接收方确认才生效；确认后保管人切换、旧保管人立即失去操作权，未确认前保管人不变；拒绝移交也不得改变保管人。
6. `Verify` 要在解压解密后的逻辑内容上重算摘要，不能只比对存储容器的摘要；一致才允许继续使用，不一致要给出首个差异位置并把证据标为可疑。
7. 证据包含多个文件时要同时保存单文件摘要与整体清单摘要，任一文件缺失判为不完整；不完整或可疑的证据不得用于结论。
8. `Release` 只对已封存且可用的证据生效，记录借出用途与归还截止时间，借期不得超过配置上限，借出期间仍要能查到保管人。
9. 借出超时未归还时，`Overdue` 自动升级并把证据冻结，冻结后不得继续借出或出具结论，归还不自动解除冻结。
10. `Destroy` 只能在保留期届满且不在借出状态时执行，销毁后保留销毁证明与摘要；已销毁证据再做任何操作返回 `ErrEvidenceDestroyed`。
11. 任何未登记的移交都要把该证据后续记录标为断链，断链证据不得用于结论，直到完成复核。
12. 快照覆盖保管链、待确认移交、借出记录与冻结状态；`Restore` 整份替换，损坏载荷返回 `ErrBadSnapshot` 且不得破坏当前可用状态。

硬约束：同一证据同一时刻只能有一个保管人，并发发起移交只能有一个成功，保管链只追加不改写；借出记录与待确认移交数量都有上限，不能靠无限追加绕过；快照必须原子读取，恢复要么全成要么全不成；进程重启后从快照恢复，保管人、待办移交与冻结状态必须与中断前一致。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发移交与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
