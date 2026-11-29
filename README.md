# batch52-go-data-crawl-04 / proxy_pool_allocator

模块路径：`gsb/batch52-go-data-crawl-04`
包名：`task`
实现文件：`proxy_pool_allocator.go`
用例目录：`tests/`

## 题面

出口代理池这周被投诉了三次：一组任务在同一个站点上每几分钟就被换一次出口，登录态反复失效；另一个站点把还在冷却中的代理又发了出去，请求连续超时；降级到通用组之后，任务跑到了别的机房，访问延迟翻了三倍。范围锁定在模块 `gsb/batch52-go-data-crawl-04` 的 `proxy_pool_allocator.go`，包名 `task`，类型 `ProxyPoolAllocator`，测试经 `gsb/batch52-go-data-crawl-04` 导入。

关键方法签名保持如下：

NewProxyPoolAllocator(cfg AllocConfig) *ProxyPoolAllocator
SetNow(now time.Time)
Add(spec ProxySpec) error
Remove(id string) error
SetAffinity(site, group string) error
Acquire(req Requirement) (Lease, error)
Release(lease Lease, outcome Outcome) error
Report(id string) (ProxyHealth, bool)
Health(id string) (float64, bool)
Drain(id string) error
Activate(id string) error
Stats() PoolStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 代理标识为空白返回 `ErrProxyRequired`，地域标签为空白返回 `ErrRegionRequired`，重复登记返回 `ErrProxyExists`。
2. 单代理并发租借不得超过配置上限，超过上限的代理不再作为候选；全池候选为空返回 `ErrNoProxy`。
3. 站点绑定代理组后优先在该组内挑选；组内全满时允许降级到通用组，降级租约要标记 `Degraded`；降级不得跨地域标签，除非配置显式允许跨区。
4. 同一任务对同一站点在粘性有效期内必须拿到同一个代理并标记 `Sticky`，粘性到期后重新挑选；代理进入冷却或被排空时粘性失效。
5. 释放时报告成功会把连续失败数清零；报告失败会让连续失败数加一，并按阶梯延长该代理的冷却，冷却时长有上限。
6. 冷却中的代理不参与挑选，冷却到期后重新参与；硬失败与软失败分别计数，冷却时长按两者之和计算。
7. 代理在粘性有效期内被移除时，持有者的下一次请求改选同组其它代理，粘性标记清除。
8. 排空中的代理不再接受新租借，候选为空返回 `ErrNoProxy`，已有租借必须等持有者释放；排空不改变已有健康数据。
9. 仍有租借在身的代理不允许移除，返回 `ErrProxyLeased`；移除后不再出现在报告里，再次移除返回 `ErrProxyNotFound`。
10. 健康分由滑动窗口的成功率与该代理登记的延迟共同决定，窗口按请求条数固定；健康分等于成功率乘以延迟因子，延迟因子为一千除以一千加平均延迟毫秒。
11. 快照保存健康窗口、冷却截止与粘性表，恢复后冷却按剩余时间继续；载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前池。
12. 池级统计给出代理数、在租数、冷却数与排空数；租借结果要能区分站点组命中与降级命中，降级次数也要计入统计。

硬性约束：租借、释放、冷却推进与淘汰共用同一把锁，并发租借不得让单代理在租数越过上限；快照必须原子读取，恢复要么全成要么全不成；单代理并发上限、冷却阶梯与冷却上限都是硬边界，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发租借与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
