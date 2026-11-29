# batch52-go-safety-net2-02

## 题面

办公区有几台机器打开内网系统时偶尔跳到外部广告页，打印机名也被人顶替成一台陌生主机，两个部门先后报障却都复现不了。抓包看是本地名称解析的应答被冒名：普通查询刚发出去，链路上就抢先回了一个地址，合法持有者随后才应答。请在模块 `gsb/batch52-go-safety-net2-02` 的 `llmnr_poison_guard.go` 中把 `LlmnrPoisonGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-02` 导入。

关键签名：

NewLlmnrPoisonGuard(cfg GuardConfig) *LlmnrPoisonGuard
SetNow(now time.Time)
Learn(o Ownership) error
Expire(at time.Time) int
ObserveQuery(q Query) error
ObserveAnswer(a Answer) (Verdict, error)
Trust(host string, level TrustLevel, ttl time.Duration) error
Report(name string) (NameReport, error)
Owner(name string) (Ownership, bool)
Addresses(name string) []string
WindowSize() int
Snapshot() ([]byte, error)
Restore(data []byte) error

行为要求：

1. `Learn` 登记名称、地址、持有者与子网，任一为空白返回 `ErrInvalidOwnership`；同一名称可登记多个合法地址，`Addresses` 返回全部地址并按字典升序稳定输出，新登记不得覆盖同名的其它地址。
2. 归属到期时刻等于登记时刻加配置租期，`Expire` 删除到期记录并返回删除条数，到期后 `Owner` 不得再把它当成有效归属。
3. 名称续租后地址发生变化时，旧地址要保留一段过渡期，正常换址不得被判成投毒。
4. `ObserveQuery` 事务标识为零返回 `ErrInvalidTransaction`，名称空白返回 `ErrInvalidName`，协议只认 `llmnr` 与 `nbtns`，其他返回 `ErrUnsupportedProtocol`；待答查询要连同来源子网与协议一起留存。
5. `ObserveAnswer` 找不到同名同事务的待答查询时判为可疑，理由记为 `unmatched-transaction`，不能因为地址恰好属于已登记名称就放行。
6. 应答来源子网与查询来源子网不一致判为可疑，理由记为 `subnet-mismatch`；已登记且未过期的可信解析器可豁免这一条，超过有效期的信任按普通来源处理。
7. 应答地址不在该名称当前登记集合内判为可疑，理由记为 `unowned-address`；同一名称的多个地址要逐个比对，命中任意一个即可。
8. 归属过期后地址只能降级为未知，不得继续判为合法，也不得回填到合法计数里。
9. 同一链路地址同时声称两个不同名称时分别判定，不能因为其中一个名称可信就整体信任该主机。
10. `Trust` 只接受 `none`、`resolver`、`host` 三级并带有效期，未知级别返回 `ErrInvalidTrustLevel`；同一主机重复设置按更新处理。
11. `Report` 汇总某名称的可疑与合法计数、来源列表和建议动作，可疑数大于零给 `block`，否则给 `allow`，来源列表按字典升序便于告警降噪；从未观察过的名称返回 `ErrUnknownName`。
12. 观察窗口按名称聚合且有容量上限，超出淘汰最久未更新的名称，`WindowSize` 不得超过配置上限，同一名称的多次观察只占一个位置。

硬约束：`ObserveAnswer` 与 `Report` 的计数共用同一临界区，并发下不得丢计或重计；快照必须原子读取，恢复要么全成要么全不成；观察窗口容量与归属租期都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发记账与快照恢复请自行构造场景核验，只做本地实现。

办公区有几台机器打开内网系统时偶尔跳到外部广告页，打印机名也被人顶替成一台陌生主机，两个部门先后报障却都复现不了。抓包看是本地名称解析的应答被冒名：普通查询刚发出去，链路上就抢先回了一个地址，合法持有者随后才应答。请在模块 `gsb/batch52-go-safety-net2-02` 的 `llmnr_poison_guard.go` 中把 `LlmnrPoisonGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-02` 导入。

关键签名：

```go
NewLlmnrPoisonGuard(cfg GuardConfig) *LlmnrPoisonGuard
SetNow(now time.Time)
Learn(o Ownership) error
Expire(at time.Time) int
ObserveQuery(q Query) error
ObserveAnswer(a Answer) (Verdict, error)
Trust(host string, level TrustLevel, ttl time.Duration) error
Report(name string) (NameReport, error)
Owner(name string) (Ownership, bool)
Addresses(name string) []string
WindowSize() int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Learn` 登记名称、地址、持有者与子网，任一为空白返回 `ErrInvalidOwnership`；同一名称可登记多个合法地址，`Addresses` 返回全部地址并按字典升序稳定输出，新登记不得覆盖同名的其它地址。
2. 归属到期时刻等于登记时刻加配置租期，`Expire` 删除到期记录并返回删除条数，到期后 `Owner` 不得再把它当成有效归属。
3. 名称续租后地址发生变化时，旧地址要保留一段过渡期，正常换址不得被判成投毒。
4. `ObserveQuery` 事务标识为零返回 `ErrInvalidTransaction`，名称空白返回 `ErrInvalidName`，协议只认 `llmnr` 与 `nbtns`，其他返回 `ErrUnsupportedProtocol`；待答查询要连同来源子网与协议一起留存。
5. `ObserveAnswer` 找不到同名同事务的待答查询时判为可疑，理由记为 `unmatched-transaction`，不能因为地址恰好属于已登记名称就放行。
6. 应答来源子网与查询来源子网不一致判为可疑，理由记为 `subnet-mismatch`；已登记且未过期的可信解析器可豁免这一条，超过有效期的信任按普通来源处理。
7. 应答地址不在该名称当前登记集合内判为可疑，理由记为 `unowned-address`；同一名称的多个地址要逐个比对，命中任意一个即可。
8. 归属过期后地址只能降级为未知，不得继续判为合法，也不得回填到合法计数里。
9. 同一链路地址同时声称两个不同名称时分别判定，不能因为其中一个名称可信就整体信任该主机。
10. `Trust` 只接受 `none`、`resolver`、`host` 三级并带有效期，未知级别返回 `ErrInvalidTrustLevel`；同一主机重复设置按更新处理。
11. `Report` 汇总某名称的可疑与合法计数、来源列表和建议动作，可疑数大于零给 `block`，否则给 `allow`，来源列表按字典升序便于告警降噪；从未观察过的名称返回 `ErrUnknownName`。
12. 观察窗口按名称聚合且有容量上限，超出淘汰最久未更新的名称，`WindowSize` 不得超过配置上限，同一名称的多次观察只占一个位置。

硬约束：`ObserveAnswer` 与 `Report` 的计数共用同一临界区，并发下不得丢计或重计；快照必须原子读取，恢复要么全成要么全不成；观察窗口容量与归属租期都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发记账与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
