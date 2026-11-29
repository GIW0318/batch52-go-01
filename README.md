凌晨的支付链路在数据库抖动后整片超时：下游只是短暂变慢，上游却把所有请求同时压了过去；等数据库恢复，熔断器仍停在打开状态，直到值班同学手工重启服务，而后半开期间放行的探测太多，刚恢复的依赖又被压垮。请在模块 `gsb/batch52-go-app-server-02` 的 `circuit_breaker_registry.go` 中修复 `CircuitBreakerRegistry`，包名 `task`，测试通过 `gsb/batch52-go-app-server-02` 导入。

关键签名：

```go
NewCircuitBreakerRegistry() *CircuitBreakerRegistry
SetNow(now time.Time)
Register(dep string, cfg Config) error
Allow(dep string, at time.Time) (Ticket, error)
Success(ticket string) error
Failure(ticket string, kind string) error
State(dep string, at time.Time) (State, error)
Trip(dep, reason string) error
Reset(dep string) error
HalfOpenQuota(dep string) (int, error)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Register` 校验依赖名与配置：窗口不小于 1、最小请求数在 1 与窗口之间、失败比例大于 0 且不超过 1、退避与票据存活期为正、半开探测数与所需成功数都不小于 1 且成功数不超过探测数；不合法返回 `ErrInvalidConfig`，空白依赖返回 `ErrInvalidDep`，重复登记返回 `ErrDuplicateDep`。
2. `Allow` 对未登记依赖返回 `ErrUnknownDep`；关闭态签发普通票据，票据带依赖名、过期时刻与半开标记。
3. 关闭态在滚动窗口内累计结果，窗口长度达到最小请求数且失败比例达到阈值时切换到打开，并从当前时刻起算下一轮退避；未达最小请求数不得提前打开。
4. 打开态的请求直接返回 `ErrCircuitOpen` 并计入拒绝；只有到达退避截止时刻才进入半开，状态查询也要如实反映这一迁移。
5. 半开态只放行配额内的探测，配额用尽后多出的请求立即返回 `ErrProbeExhausted` 并计入拒绝，不得排队等待已有探测的结果。
6. 半开态累计成功达到配置阈值才关闭并清空滚动窗口；达到阈值前状态保持半开，探测成功数要按依赖分别累计。
7. 半开态出现一次计入的失败立即重新打开，并从这次失败的时刻重新计算退避，未完成的探测次数清零。
8. 熔断次数增加只延长下一次打开的等待时长，不改变半开关闭所需的成功次数；连续多次打开后阈值仍以配置为准。
9. 被配置为不计入的失败类型只增加忽略计数，不改变状态、不清空探测进度、不延长退避；只有计入的失败才参与失败比例与重新打开。
10. 票据一次性使用：重复提交返回 `ErrTicketUsed`，超过存活期返回 `ErrTicketExpired`，空白失败类型返回 `ErrInvalidKind`；过期票据不得再生效。
11. `Trip` 强制打开并从当前时刻起算退避，空白原因返回 `ErrInvalidReason`；`Reset` 回到关闭态并清空窗口、探测进度与熔断次数，但不抹掉累计统计。
12. `HalfOpenQuota` 返回当前半开态剩余探测数，非半开态返回 0；`Stats` 汇总签发、成功、失败、忽略、拒绝与打开次数；`Snapshot` 覆盖依赖配置、窗口、半开计数、退避截止与未用票据，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot`。

硬约束：`Allow`、结果上报、状态迁移与票据核销共用同一临界区，同一票据的并发成功只能有一个生效；滚动窗口长度、半开探测配额与票据存活期都是硬顶；快照与恢复必须原子，恢复后未过期票据仍可核销；重启不影响已打开的退避截止时刻。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发探测与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-app-server-02`；包名：`task`；实现文件：`circuit_breaker_registry.go`；测试文件：`tests/test_circuit_breaker_registry_test.go`。
