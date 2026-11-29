# batch52-go-safety-auth-05 / credential_checkout_vault

模块路径：`gsb/batch52-go-safety-auth-05`
包名：`task`
实现文件：`credential_checkout_vault.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth-05` 导入实现）

## 题面

共享账号凭据的借出台账上周连出三件事：一名值班工程师借走数据库口令后忘了归还，第二天另一个人照样借到了同一代口令，两个人同时用同一份凭据操作，审计里只有一条借出记录；第二件事是借出到期后系统直接把这把口令发给了下一位申请人，中间没有任何冻结，事后追查时谁也说不清那段时间到底谁在用；第三件事更离谱，某人归还时提交的口令和上一代一模一样，系统照单全收，代次历史里出现了重复条目，旧口令等于从未失效。复盘认为，借出、到期、归还与轮换四个环节各写各的，既没有独占约束，也没有代次校验。问题落在模块 gsb/batch52-go-safety-auth-05 的 credential_checkout_vault.go，包名为 task，类型 CredentialCheckoutVault，测试经 gsb/batch52-go-safety-auth-05 导入。

关键方法签名保持如下：

NewCredentialCheckoutVault(cfg VaultConfig) *CredentialCheckoutVault
SetNow(now time.Time)
Register(tenant, account string, cred Credential) error
Checkout(tenant, account, holder string, ttl time.Duration) (Lease, error)
Renew(leaseID string, extend time.Duration) (Lease, error)
Checkin(leaseID string, rotated Credential) (State, error)
ForceReclaim(leaseID, reason string) (State, error)
Rotate(tenant, account string, cred Credential) (State, error)
Queue(tenant, account string) ([]Waiter, error)
RequestNext(tenant, account, holder string) (Lease, error)
Status(account string) (State, error)
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. Register 校验租户、账号与凭据：空白租户返回 ErrInvalidTenant，空白账号返回 ErrInvalidAccount，强度低于配置下限返回 ErrWeakCredential，代次小于一返回 ErrInvalidGeneration，重复登记返回 ErrAccountExists。
2. Checkout 在账号空闲时直接起租，租约要带非空标识、持有人、当前代次与到期时刻；借出时长超过配置上限时按上限截断。
3. Checkout 遇到已借出时把持有人放进有界等待队列并返回 ErrBusy；同一持有人对同一账号重复借出按幂等处理，返回原租约，不占第二个名额。
4. 等待队列是有界队列，排满后再申请返回 ErrQueueFull，已在队列中的持有人不会重复入队，队列位置按加入顺序从一排起。
5. RequestNext 只服务队首，非队首返回 ErrNotNext，队列为空返回 ErrQueueEmpty；服务成功时按配置的最长借出时长起租，并把该持有人移出队列，后续排队者整体前移。
6. Renew 只对未结束的租约生效，已结束的租约返回 ErrLeaseClosed，未知租约返回 ErrLeaseNotFound，非正延长时长返回 ErrInvalidTTL，累计借出时长不得超过配置上限。
7. Checkin 提交的新凭据要过强度校验，低于下限返回 ErrWeakCredential，本次归还不生效，原租约继续保持借出，账号仍然处于已借出状态。
8. 归还提交的新凭据若与历史代次重复，整次归还失败，原租约继续保持借出，账号不得因此变成可用。
9. 到期未归还时先冻结该凭据再按策略强制回收，冻结期间排队者拿到的是冻结状态，而不是一份新的租约。
10. ForceReclaim 要求非空原因，回收后租约结束、账号进入冻结；强制回收之后原持有人再次申请时排到队尾，不能沿用原来的租约。
11. Rotate 用于在冻结状态下换入新代次凭据，强度与代次校验口径和归还一致，成功后解冻账号并允许队列继续推进。
12. Sweep 回收到期租约并返回条数，重复清扫不重复计数；Status 给出代次、是否可用、是否冻结、当前持有人与队列长度；快照要保留账号、租约、队列与冻结标记，恢复后借出关系不变，载荷损坏返回 ErrBadSnapshot。

硬性约束：同一账号的并发借出只能有一个成功，其余按排队处理，队列长度与借出时长都是硬上限；快照必须原子读取，恢复要么全成要么全不成，重启后借出关系、队列顺序与代次历史不得丢失；凭据代次只增不减，历史代次不得复用。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发借出与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
