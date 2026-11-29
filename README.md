周二凌晨，采集集群的出口代理轮换突然失控：同一批出口被反复租给不同站点，某电商站点在十分钟内连续触发风控，同一地域的其他站点也被一起拖成超时；值班同事重启进程后，正在退避的代理立刻重新上线，健康分、封禁状态与代际号全部归零，运维只能手工把整池下线。请在模块 `gsb/batch52-go-data-crawl2-01` 的 `proxy_pool_broker.go` 中补全 `ProxyPoolBroker`，包名 `task`，测试经 `gsb/batch52-go-data-crawl2-01` 导入。

关键签名：

```go
NewProxyPoolBroker(cfg Config) *ProxyPoolBroker
SetNow(now time.Time)
Register(p Proxy) error
Lease(host string, need Region) (Lease, error)
Report(id string, outcome Outcome) error
Release(lease Lease) error
Ban(id string, d time.Duration) error
SetQuota(region string, n int) error
Score(id string) (int, error)
Stats() Stats
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 登记出口时编号、出口地址与地域都必须非空，前两者空白返回 `ErrInvalidProxy`，地域空白返回 `ErrInvalidRegion`；重复编号返回 `ErrDuplicateProxy`，超过 `MaxProxies` 返回 `ErrProxyLimit`，被拒绝的登记不占用名额。
2. `Lease` 的站点必须非空，否则返回 `ErrInvalidHost`；指定地域没有可用出口返回 `ErrNoProxy`，`RegionAny` 表示不限地域。
3. 候选出口必须未处于全局封禁、未处于退避、且该出口对目标站点的在用租约数小于 `MaxPerSite`；在候选里选健康分最高者，同分按出口编号升序。
4. 地域配额只按该地域的在用租约计数，超额返回 `ErrQuotaExceeded` 并累加 `Stats().QuotaRejects`；一个地域超额不得影响其它地域的租借。
5. `SetQuota` 只接受正数，否则返回 `ErrInvalidQuota`；新配额低于该地域当前在用数时返回 `ErrQuotaExceeded` 且保持原配额。
6. 健康分初始一百，成功加四、超时减八、连接错误减十、内容拦截减十六，结果夹在零到一百之间；成功一次把连续失败计数清零，连续失败计数决定是否进入退避，低于六十不计入 `Stats().Healthy`。
7. 连续失败达到 `FailThreshold` 后进入指数退避，时长从 `BackoffBase` 起逐次翻倍并以 `BackoffMax` 封顶；退避期内该出口不被租借，截止时刻之后自动恢复候选。
8. `Report` 的参数是租约编号，未知或已结束的租约返回 `ErrUnknownLease`；一次上报同时结束租约并释放站点并发位与地域配额，同一租约重复上报按未知处理。
9. `Release` 只接受当前有效的租约，重复归还、过期回收后归还或代际号不符都返回 `ErrUnknownLease`；每次新租约的代际号严格递增，旧代际的归还不得释放新租约，也不得改动健康分。
10. 租约超过 `LeaseTTL` 失效，`Sweep(now)` 回收过期租约并返回条数，同时累加 `Stats().Reclaimed`，回收后的并发位与配额可立即复用。
11. `Ban` 只接受正的封禁时长，封禁期内该出口不被任何站点租借；内容拦截比连接错误扣分更重但不直接全局封禁，只在 `SiteBan` 时长内禁止该出口访问触发拦截的站点，同一出口对其它站点仍可租借。
12. `MaxProxies`、`MaxPerSite` 与退避、封禁记录都是硬上限；`Stats` 的 `Proxies`、`Leased`、`Healthy`、`Backoff`、`Reclaimed` 分别给出登记数、在用租约数、健康数、退避数与回收数；`Snapshot` 必须保留健康分、连续失败数、退避截止、封禁截止、配额、代际号与计数，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：登记、租借、上报、归还、封禁与回收共用同一临界区，并发租借不得突破地域配额，也不得把同一位站点并发位发两次；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
