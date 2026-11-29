# gsb/batch52-go-safety-net-01

## 题面

周一早上两个办公区的无线认证同时出问题：一部分笔记本卡在方法协商阶段反复重试，另一部分虽然连上了，审计里却看到外层匿名身份与隧道内的真实身份对不上；还有一台控制器在分片重组时内存一路涨到被系统杀掉。问题落在模块 gsb/batch52-go-safety-net-01 的 eap_method_arbiter.go，包名 task，类型 EapMethodArbiter，测试经 gsb/batch52-go-safety-net-01 导入。

关键方法签名保持如下：

NewEapMethodArbiter() *EapMethodArbiter
Begin(peer string, cfg PortConfig) (Session, error)
Offer(sessionID string, methods []string) ([]string, error)
Select(sessionID string, method string) (Step, error)
Fragment(sessionID string, part []byte) (Step, error)
BindIdentity(sessionID string, outer string, inner string) error
Finish(sessionID string, result Result) (Verdict, error)
Policy(tenant string) (MethodPolicy, error) 与 SetPolicy(tenant string, p MethodPolicy) error
Abort(sessionID string, reason string) error
Active(sessionID string) (Session, bool)
Snapshot() ([]byte, error) 与 Restore(data []byte) error

需要修好的行为：

1. 对端、端口、租户、登记的匿名身份任一为空白，或分片预算非正时，Begin 返回 ErrInvalidPort，被拒的请求不得占用会话标识。
2. 租户没有下发方法策略时 Begin 返回 ErrPolicyMissing；SetPolicy 遇到空方法表、重复方法或隧道方法不在方法表内时返回 ErrInvalidPolicy。
3. 候选集合取端口允许集合与租户策略的交集，Offer 按策略里从强到弱的顺序返回；策略里未列出的方法即使对端首选也不出现在候选列表。
4. Select 只接受上一次 Offer 给出的候选，不在候选内的方法返回 ErrMethodRejected；方法强度只允许持平或下降，出现回升返回 ErrUpgradeRejected。
5. 同一会话对同一方法重复选择只推进一次，第二次返回 ErrDuplicateMethod，多路协商同时到达时只能有一个成功。
6. BindIdentity 要求外层身份与登记值一致，内层身份非空且不等于外层，否则返回 ErrIdentityUnbound。
7. Finish 要求会话已经选过方法且结果里的方法与所选一致，隧道方法在未绑定内外身份时不得判定通过；认证失败也要给出明确的拒绝结论。
8. Fragment 按会话累计字节与片数，空分片返回 ErrFragmentEmpty，超出字节或片数上限返回 ErrFragmentBudget；分片链中途被丢弃后会话回到方法协商起点，已消耗的字节预算不退还。
9. Select 重置当前分片链的字节与片数，但会话累计消耗的预算继续扣着；Step 要如实给出当前链的字节、片数与剩余预算。
10. 同一端口上开始新会话时，旧会话未完成的分片链立即作废，但不释放它已经记账的配额。
11. Abort 关闭会话并记下原因，已关闭的会话再收到 Select、Fragment 或 Abort 一律返回 ErrSessionClosed，Active 不再返回该会话。
12. 快照要保留每个会话已选的方法、强度位置与剩余分片预算，恢复后继续分片与降级判定；载荷损坏返回 ErrBadSnapshot，且不得破坏当前台账。

硬性约束：同一会话的协商与分片必须在同一临界区推进，并发重协商只能有一个成功；快照必须原子读取，恢复要么全成要么全不成，重启后已选方法与剩余预算不得丢失；分片字节数与片数是硬上限，超限整链丢弃而不是截断放行。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发协商与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch52-go-safety-net-01
go test ./... -count=1
```

- 模块路径：`gsb/batch52-go-safety-net-01`
- 包名：`task`（实现文件 `eap_method_arbiter.go`）
- 测试包：`tests/test_eap_method_arbiter_test.go`，经 `gsb/batch52-go-safety-net-01` 导入
