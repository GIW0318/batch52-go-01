# batch52-go-safety-auth-04 / identity_merge_journal

模块路径：`gsb/batch52-go-safety-auth-04`
包名：`task`
实现文件：`identity_merge_journal.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth-04` 导入实现）

## 题面

客服后台这个季度反复出现同一个自然人两个账号的工单：员工先用旧邮箱注册过一个账号，入职后又拿到一个新账号，两边的密码、组和登记设备各有一半，客服手工把旧账号的组挂到新账号上，结果旧账号照样能登录，权限也没有收回来。更麻烦的是，一个账号同时在两条合并申请里被当成被合并方，两条申请各自通过、先后执行，最后同一个账号被搬了两次，工单里多出一份凭据。还有一起撤回事故：合并做完第二天业务发现认错了人，要求拆回去，系统却把两边的凭据混在一起，谁也说不清哪一条属于谁。复盘确认，账号合并既没有主从裁定，也没有可回放的日志，更没有限制一个账号同时只处于一条未完成的合并里。问题落在模块 gsb/batch52-go-safety-auth-04 的 identity_merge_journal.go，包名为 task，类型 IdentityMergeJournal，测试经 gsb/batch52-go-safety-auth-04 导入。

关键方法签名保持如下：

NewIdentityMergeJournal(cfg MergeConfig) *IdentityMergeJournal
SetNow(now time.Time)
RegisterAccount(tenant, subject string, assets Assets) error
AssetsOf(tenant, subject string) (Assets, error)
Propose(tenant string, primary, secondary string, evidence []Proof) (MergeID, error)
Approve(mergeID, approver string) (MergeID, error)
Execute(mergeID string) (Result, error)
Revert(mergeID, reason string) (Result, error)
Resolve(tenant, subject string) (Canonical, error)
Conflicts(mergeID string) ([]Conflict, error)
History(subject string) ([]Event, error)
Purge(mergeID string) error
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. RegisterAccount 校验租户与主体：空白租户返回 ErrInvalidTenant，空白主体返回 ErrInvalidSubject；同一租户内重复登记返回 ErrAccountExists；AssetsOf 查询不存在的账号返回 ErrAccountNotFound。
2. Propose 要求两端账号都已登记，主从相同返回 ErrSameSubject，证据为空返回 ErrEvidenceRequired；返回的合并记录要带非空标识并处于待审状态，此时解析关系仍是各自独立。
3. 合并期间任一方发起新的合并提案一律拒绝，直到前一条完成或撤销。
4. Approve 只接受待审状态的记录，审批人为空白返回 ErrApproverRequired，重复审批返回 ErrMergeState；审批人与时间要写进日志。
5. Execute 只接受已批准的记录，未审批直接执行返回 ErrMergeState；执行后主账号接管从账号的凭据、组与设备，按类型去重后计数，从账号再到主账号的解析要把合并标识带出来。
6. 同类型凭据在两个账号各有一份时整条合并失败，不做保留哪一份的猜测，两端账号的资产保持原样。
7. 重复执行同一条已完成的合并按幂等处理，返回同一份结果，不重复搬迁资产，也不重复累加计数。
8. Revert 只接受已执行的记录，原因为空白返回 ErrReasonRequired；拆分窗口内要把凭据、组与设备各自还给原账号，并让从账号重新解析回自己。
9. 拆分窗口到期后仍可查询合并历史，但不再接受拆分请求。
10. History 按序号升序返回某个主体的日志，合并之后必须还能看到它合并前各自的登记与审批记录；日志条数与拆分窗口都是硬上限，超出按最旧淘汰。
11. Purge 只允许清理已完成或已撤销的记录，待审或已批准返回 ErrMergeState；清理后合并关系保留，但审批入口不再可用。
12. Sweep 清理超过提案存活期的待审记录并返回条数；快照要保留账号资产、别名、合并记录与日志，恢复后解析关系与资产计数不变，载荷损坏返回 ErrBadSnapshot。

硬性约束：同一条合并被并发执行时只能搬迁一次，其余调用拿到同一份结果，资产计数不得翻倍；快照必须原子读取，恢复要么全成要么全不成，重启后别名与日志不得丢失；提案存活期、拆分窗口与单个主体的日志条数都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发执行与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
