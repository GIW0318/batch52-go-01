季度审计前一周，风控平台连着报出两类问题：一批三个月前登记的临时风险例外已经到期，扫描结果却仍被判为已接受；另一批资产从核心库迁到测试环境后，旧范围里的例外依旧覆盖它们。更麻烦的是，同一个风险对同一台资产被两个团队各提了一条例外，报表上出现两条并行记录，续期时谁也说不清哪条有效。请在模块 `gsb/batch52-go-safety-other2-01` 的 `risk_exception_register.go` 中把 `RiskExceptionRegister` 的登记、审批、匹配与到期链路理顺，包名 `task`，测试经模块路径导入。

关键签名：

```go
NewRiskExceptionRegister(cfg RegisterConfig) *RiskExceptionRegister
SetNow(now time.Time)
Submit(req ExceptionRequest) (Exception, error)
Approve(id, approver string, at time.Time) (Exception, error)
Match(assetID, riskID string) (Exception, bool)
Renew(id, approver string, at, newExpiry time.Time) (Exception, error)
Revoke(id, actor, reason string, at time.Time) error
ExpireAt(now time.Time) int
Get(id string) (Exception, bool)
History(id string) []ExceptionRevision
SetAssetTags(assetID string, tags []string) error
RevokeCompensating(id, measure string, at time.Time) error
Snapshot() ([]byte, error)
Restore(data []byte) error
```

需要修复的行为：

1. 提交例外必须同时给出风险编号、资产或标签范围、至少一条补偿措施以及晚于提交时刻的到期时间；缺项分别返回 `ErrInvalidRisk`、`ErrInvalidScope`、`ErrMissingCompensation`、`ErrInvalidExpiry`，被拒提交不得占用编号或写入匹配索引。
2. 例外须由两名不同审批人依次确认才生效；空审批人返回 `ErrInvalidApprover`，同一人重复确认返回 `ErrDuplicateApprover`，已生效记录再审批返回 `ErrAlreadyApproved`。
3. 只有已生效且仍有效的例外参与匹配；待审批、待复核、已过期、已撤销的例外一律不参与，匹配只认当前代际。
4. 范围由资产、标签与风险编号组合而成；精确资产范围优先于标签范围，约束维度越多越具体，同具体度取最近生效的一条。
5. 同一风险对同一资产的重复提交要合并到原记录，范围与补偿措施按集合去重后累加，不得产生并行记录；合并保留首次提交时间与审批进度。
6. 到达到期时刻立即失配，宽限期只用于告警话术，不得延长放行；`ExpireAt` 扫描到期记录并返回转为失效状态的条数。
7. 续期只能在到期前发起，新到期时间必须晚于原到期时间，续期后的生效起点接续原到期时刻，不得追溯覆盖已经过去的时间；到期后或时间不前进分别返回 `ErrRenewalAfterExpiry`、`ErrRenewalNotExtending`。
8. 每次续期保留旧代际并生成新代际，历史记录要带审批人、时间与新旧到期时间；续期次数受配置上限约束，超出返回 `ErrRenewalLimit`。
9. 提前撤销立即停止匹配，撤销人、原因与时间写入历史；重复撤销返回 `ErrAlreadyRevoked`，撤销不得删除原记录。
10. 资产标签变更后，依赖旧标签范围的例外必须马上失配，即使尚未到期也不能继续覆盖；精确资产范围不受标签变化影响。
11. 补偿措施被单独撤销时，该例外要进入待复核并停止匹配，直到重新确认后才能恢复，不能继续按原状态放行。
12. 快照要覆盖例外链、审批记录、资产标签与匹配索引；`Restore` 整份替换，损坏载荷返回 `ErrBadSnapshot` 且不得破坏当前可用状态。

硬约束：审批、匹配、续期、撤销与到期扫描共用同一临界区，同一记录的并发审批只能有一个最终生效者，读方不得看到半更新状态；快照必须原子读取，恢复要么全成要么全不成；例外条数、续期次数与范围条目都有硬上限，不能靠无限追加绕过；进程重启后从快照恢复，匹配结果与中断前一致。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发审批与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
