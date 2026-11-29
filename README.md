周三上午，两家客户的采集任务在同一台渲染机上互相串了登录态：甲客户的任务在乙客户的账号页面上提交了表单，另一批任务在浏览器崩溃后被重新分配，新任务拿到的却是崩溃前没来得及清理的页面；运维下午扩容后，闲置上下文没有按预期回收，内存一路涨到节点被驱逐。请在模块 `gsb/batch52-go-data-crawl2-02` 的 `browser_context_pool.go` 中补全 `BrowserContextPool`，包名 `task`，测试经 `gsb/batch52-go-data-crawl2-02` 导入。

关键签名：

```go
NewBrowserContextPool(cfg Config) *BrowserContextPool
SetNow(now time.Time)
SetProfile(id string, profile Profile) error
Acquire(job Job) (Ctx, error)
Release(ctx Ctx, keep bool) error
Reset(ctx Ctx) error
Health(ctx Ctx) (State, error)
Recycle(ctx Ctx, reason string) error
Stats() Stats
SetCapacity(n int) error
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error
IsRetryable(err error) bool
```

行为要求：

1. `SetProfile` 要求 profile 编号与代理地址非空白、权重非负，否则返回 `ErrInvalidProfile`；同一编号再次设置按更新处理，新增编号超过 `MaxProfiles` 返回 `ErrProfileLimit`。
2. `Acquire` 只接受已登记的 profile，未知返回 `ErrUnknownProfile`；返回的上下文必须带上 profile 绑定与写模式标记。
3. 同时在用的上下文总数不得超过 `Capacity`，同一 profile 的在用上下文数不得超过 `PerProfile`；容量耗尽且没有可复用的闲置上下文时返回 `ErrCapacity`，`Stats` 的 `Live`、`Busy`、`Idle` 分别给出在用、忙碌与闲置数量。
4. 同一 profile 同时只允许一个写租约，其余写请求按任务等待时长排队，等待超时返回 `ErrQueueTimeout` 并累加 `Stats().QueueTimeouts`；`ErrCapacity` 与 `ErrQueueTimeout` 都必须被 `IsRetryable` 判为可重试。
5. 只读请求复用同一 profile 的现有上下文而不复制 cookie 与本地存储；只要还有只读租约在生效，写请求必须排队或失败，不得把共享状态改写后再交给读者。
6. `Release` 只接受当前有效的上下文句柄，未知或代际不符的句柄返回 `ErrUnknownContext`；keep 为真时保留状态，把上下文转为闲置并记录闲置时刻，profile 绑定不变；新建上下文的代际号从一开始，沿用同一上下文编号时把代际号加一；`Health` 按句柄给出忙碌、闲置或崩溃状态，未知句柄同样返回 `ErrUnknownContext`。
7. `Release` 的 keep 为假时清空状态并释放占用的容量位，下一次租借必须得到全新的上下文编号，同时累加 `Stats().Cleared`。
8. `Reset` 清空指定上下文的 cookie 与本地存储并释放写锁，上下文保留原编号继续可用，清理次数计入 `Stats().Cleared`。
9. 闲置时间超过 `IdleTTL` 的上下文在下次租借或 `Sweep` 时按清空处理而不是直接销毁，profile 绑定与容量位保留，`Sweep` 返回本次清空的条数。
10. `Recycle` 要求给出非空原因，否则返回 `ErrInvalidReason`；被回收的上下文立即让出容量并累加 `Stats().Recycled`，同 profile 的下一次租借按代际号加一重建；崩溃的旧句柄仍可用 `Health` 查到崩溃状态，但不能再被租借。
11. `SetCapacity` 只接受正数，低于当前在用上下文数时返回 `ErrCapacityBusy` 并保持原值，扩容立即生效。
12. `Snapshot` 覆盖 profile 登记、上下文绑定、闲置时刻、代际号与计数，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前可用状态。

硬约束：租借、归还、重置、回收与闲置清理共用同一临界区，并发租借不得出现两个写租约，也不得突破总容量与单 profile 上限；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发争抢与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
