# gsb/batch52-go-safety-net-03

## 题面

出向 TLS 检查上线一周后，安全组收到两类互相矛盾的工单：一家租户的网银域名被解密检查后页面直接报错，另一家租户的内部系统在策略要求检查之后仍然走了旁路；值班同学临时开的旁路票据被同一个人反复使用，也查不出是哪条例外放行的，事后统计里连检查、旁路、拒绝各占多少都对不上。问题落在模块 gsb/batch52-go-safety-net-03 的 tls_intercept_arbiter.go，包名 task，类型 TlsInterceptArbiter，测试经 gsb/batch52-go-safety-net-03 导入。

关键方法签名保持如下：

NewTlsInterceptArbiter() *TlsInterceptArbiter
SetNow(now time.Time)
Decide(conn ConnInfo, tenant string) (Verdict, error)
Explain(conn ConnInfo) (Trace, error)
Pin(clientID string, host string, mode string) error 与 Unpin(clientID string, host string) error
GrantBypass(tenant string, host string, requester string, ttl time.Duration) (Ticket, error)
RedeemBypass(ticket string, conn ConnInfo) (Verdict, error)
SetPolicy(tenant string, p InterceptPolicy) error 与 Publish(tenant string) (Version, error)
Stats(tenant string) (Counters, error)
Snapshot() ([]byte, error) 与 Restore(data []byte) error

需要修好的行为：

1. 缺租户策略时 Decide 返回 ErrNoPolicy；租户空白返回 ErrInvalidTenant，主机空白返回 ErrInvalidConn。
2. SetPolicy 的模式与类别动作只接受检查、旁路、拒绝三种取值，其它取值返回 ErrInvalidMode；票据上限为负返回 ErrInvalidPolicy。
3. 裁决按租户策略、类别、钉扎例外、临时票据的顺序求值：类别按最长后缀命中，拒绝一旦得出就不能被后续环节推翻。
4. 钉扎客户端在策略要求强制检查时仍然旁路，但每次都要留下一条例外依据，并在计数里单独体现。
5. Publish 递增租户版本并立刻让旧版本的缓存结论失效，下一次裁决必须按新策略重新求值。
6. 在途连接按建立时的策略版本走完，不回滚也不重新裁决，统计里单独计一档。
7. 旁路票据绑定申请人与主机，有效期非正返回 ErrInvalidTTL；过期后即使从未使用也不再放行，兑换时客户端或主机不符返回 ErrTicketMismatch。
8. 旁路票据兑换后立刻作废，同一票据第二次出示按拒绝处理。
9. 每租户未使用且未过期的票据数量设上限，超出发放返回 ErrTicketQuota。
10. Pin 只接受旁路模式，客户端或主机空白返回 ErrInvalidConn，模式不符返回 ErrInvalidPinMode；Unpin 对不存在的钉扎返回 ErrPinNotFound。
11. Stats 给出裁决总数与检查、旁路、拒绝三类计数，未知租户返回零值计数。
12. 快照要保留策略、版本、钉扎、票据与计数，恢复后钉子与票据仍按原绑定生效；载荷损坏返回 ErrBadSnapshot。

硬性约束：同一租户的裁决与策略发布必须互斥推进，发布期间不得让一次裁决同时读到新旧两份策略；快照必须原子读取，恢复要么全成要么全不成，重启后已发布版本与未使用票据不得回退；票据数量与每租户触发次数都是硬上限，超出只能拒绝。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；策略发布与票据并发兑换请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch52-go-safety-net-03
go test ./... -count=1
```

- 模块路径：`gsb/batch52-go-safety-net-03`
- 包名：`task`（实现文件 `tls_intercept_arbiter.go`）
- 测试包：`tests/test_tls_intercept_arbiter_test.go`，经 `gsb/batch52-go-safety-net-03` 导入
