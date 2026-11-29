# batch52-go-infra-cloud-04 / quota_admission_ledger

模块路径：`gsb/batch52-go-infra-cloud-04`
包名：`task`
实现文件：`quota_admission_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-cloud-04` 导入实现）

## 题面

值班这周遇到一串对不上的帐：配额面板显示还剩一半额度，新工作负载却全部被拒；另一个团队把配额下调之后，已经在跑的负载被统一驱逐，业务说好的不中断直接破了；还有一次申请被驳回后重新提交，取消过的旧申请仍然占着额度，新申请反而进不来；运维按实际用量对账，把数字改高之后又被系统清掉。复核发现，准入预留、正式占用和作用域过滤是三条各自记账的路径，票据也没有统一的终态。问题落在模块 gsb/batch52-go-infra-cloud-04 的 quota_admission_ledger.go，包名为 task，类型 QuotaAdmissionLedger，测试经 gsb/batch52-go-infra-cloud-04 导入。

关键方法签名保持如下：

NewQuotaAdmissionLedger(cfg LedgerConfig) *QuotaAdmissionLedger
DefineQuota(q Quota) error
Admit(req Request) (Decision, error)
Commit(ticket string) error
Cancel(ticket string) error
Release(owner string) error
Usage(quota string) (Usage, error)
Reconcile(observed map[string]int64) error
SetScope(scope Scope) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. DefineQuota 要求名称为非空白、请求量与限制量至少一类非空、每项上限为正，否则返回 ErrInvalidQuota；同名配额重复定义返回 ErrQuotaExists。
2. 配额引用了未注册的作用域时返回 ErrScopeNotFound；SetScope 对空白名称返回 ErrInvalidScope，命名空间与优先级类都为空也返回 ErrInvalidScope，同名作用域按整体替换。
3. Admit 对空白所有者返回 ErrInvalidRequest，配额不存在返回 ErrQuotaNotFound，被拒请求不得占用任何额度。
4. 硬上限按资源分别记账，请求量与限制量分开累计；任一资源超出上限时整单拒绝并返回 ErrExceeded，Decision 的 Allowed 为假、Reason 记为 exceeded，不得部分扣减。
5. 未提交的预留一经签发即计入用量，取消或超时后释放，同一票据不能重复扣减。
6. Commit 把预留转为正式占用，票据一次性使用；未知票据返回 ErrTicketNotFound，已关闭的票据再次提交返回 ErrTicketUsed。
7. 配额下调到低于已用量时不驱逐已有负载，后续准入全部拒绝，直到用量回落到上限以下。
8. 未声明请求量的工作负载只落在尽力而为作用域，不参与请求量统计，但仍受限制量上限约束。
9. 带作用域的配额只统计匹配该作用域的请求，作用域不匹配的请求不占这份配额的额度。
10. Reconcile 的观测用量出现负值时返回 ErrInvalidUsage，对账按资源覆盖请求量账目；对账把用量抬到上限之上时不驱逐已有负载，但新的准入全部拒绝直到用量回落。
11. Release 按所有者归还其全部正式占用，所有者没有任何占用时返回 ErrOwnerNotFound；Usage 返回该配额按资源的请求量、限制量与未关闭票据数。
12. 快照保留配额定义、作用域、票据状态与用量账目，恢复后准入判定与中断前一致；载荷损坏返回 ErrBadSnapshot 且不得破坏现有账本；Stats 汇总配额数、未关闭票据数、已提交数与占用所有者数。

硬性约束：同一配额的准入必须串行化，并发准入不得让任一资源的用量越过硬上限，票据的签发、提交与取消都必须在同一临界区内完成；快照必须原子读取，恢复要么全成要么全不成，重启后已提交用量与票据状态不得丢失；每所有者的未关闭票据数、每配额的资源项数与作用域数量都有硬上限，超限返回错误而不是无限追加。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发准入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
