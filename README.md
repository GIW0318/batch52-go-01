# gsb/batch52-go-safety-net-04

## 题面

邮件网关切换到新的授权矩阵后，客服陆续收到退信和重复投递两类投诉：有的员工用同一个账号从两个出口地址发信，一个地址还能发、另一个地址被判超额；有的客户在配额刚满时收到的是永久退信而不是稍后重试；还有转发域与本地域同名的场景，出站配额被白白扣掉。问题落在模块 gsb/batch52-go-safety-net-04 的 relay_auth_matrix.go，包名 task，类型 RelayAuthMatrix，测试经 gsb/batch52-go-safety-net-04 导入。

关键方法签名保持如下：

NewRelayAuthMatrix() *RelayAuthMatrix
SetNow(now time.Time)
Load(tenant string, rules []Rule) error
Authorize(env Envelope, client ClientInfo) (Verdict, error)
Attribute(client ClientInfo) (Principal, error)
Quota(principal string) (Budget, error) 与 Charge(principal string, size int64) error
Defer(env Envelope, until time.Time) error 与 Release(env Envelope) error
Explain(env Envelope) (Trace, error)
Sweep(now time.Time) int
Snapshot() ([]byte, error) 与 Restore(data []byte) error

需要修好的行为：

1. Load 的空规则集返回 ErrNoRules；租户空白、规则标识空白、本地域与转发域都为空、授权网段不是合法 CIDR、配额非正，一律返回 ErrInvalidRule 且不覆盖已有规则。
2. 同一租户再次 Load 时整份替换旧规则，旧规则里的转发域立刻失效。
3. 判定顺序固定为信封字段、发信域、认证状态、来源网段、收件域、配额，任一环节不满足就整封拒绝，不允许匿名客户端向外部域中继。
4. 发信域不属于本地域返回 ErrSenderNotLocal；未认证或认证名为空返回 ErrNotAuthenticated；来源地址不在授权网段返回 ErrSourceNotAuthorized。
5. 收件域既不在本地域也不在转发域返回 ErrRelayDenied；任一信封字段非法返回 ErrInvalidEnvelope。
6. 收件域全部是本地域时按本地投递处理，不消耗出站配额，判定结果里的剩余配额与原配额一致。
7. 转发按信封字节计费，配额按认证主体归一；同一认证主体从两个不同出口地址发信只共享一份配额，不会各自拿到一份。
8. 配额不足时返回可重试的延期结论与固定的重试间隔，不扣减配额；延期次数用尽后才升级为永久拒绝并写入原因。
9. 收件域同时登记为本地域与转发域时按本地投递处理，不占用出站配额。
10. Charge 拒绝非正字节数并返回 ErrInvalidSize，未知主体返回 ErrPrincipalUnknown，超额返回 ErrQuotaExceeded。
11. Defer 与 Release 管理单个信封的延期，重复释放返回 ErrNotDeferred；Sweep 清掉到期条目并返回条数。
12. 快照要保留规则、每个主体的配额账本与待延期信封，恢复后仍按原配额与规则判定；载荷损坏返回 ErrBadSnapshot。

硬性约束：同一主体的配额扣减必须在同一临界区完成，并发授权不得让已用字节超过上限；快照必须原子读取，恢复要么全成要么全不成，重启后配额账本与延期队列不得丢失；配额、延期次数与延期总时长都是硬上限，不能靠无限延期绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发授权与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch52-go-safety-net-04
go test ./... -count=1
```

- 模块路径：`gsb/batch52-go-safety-net-04`
- 包名：`task`（实现文件 `relay_auth_matrix.go`）
- 测试包：`tests/test_relay_auth_matrix_test.go`，经 `gsb/batch52-go-safety-net-04` 导入
