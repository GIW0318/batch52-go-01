# batch52-go-infra-sre2-01 / health_probe_aggregator

模块路径：`gsb/batch52-go-infra-sre2-01`
包名：`task`
实现文件：`health_probe_aggregator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre2-01` 导入实现）

## 题面

值班室在凌晨两点被同一批呼叫轮番叫醒：订单服务明明还能接单，健康页面却整片飘红；运维照着页面把两个副本同时重启，流量切走之后又发现真正出问题的只是一个可选只读副本；紧接着发布窗口里同一个组件在两分钟内红了又绿、绿了又红，通知群被刷了几十条，值班同学根本找不到第一次恶化的时间点。回看实现，健康汇总只保存最近一次探测结果，没有连续成功与连续失败的累积，也没有把依赖的健康算进来，探测上报不按时间点去重，进程重启后所有计数直接清零。修复落在模块 gsb/batch52-go-infra-sre2-01 的 health_probe_aggregator.go，包名为 task，类型为 HealthProbeAggregator，测试经 gsb/batch52-go-infra-sre2-01 导入。

关键方法签名保持如下：

NewHealthProbeAggregator() *HealthProbeAggregator
DefineComponent(c Component) error
DefineProbe(p Probe) error
Report(probe string, r Result) error
Health(component string, at int64) (Health, error)
SetDependencies(component string, deps []string) error
Silence(component string, until int64) error
SetThreshold(t Threshold) error
History(component string, from, to int64) ([]Transition, error)
Explain(component string) (Report, error)
Components() []string
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 组件名去掉首尾空白后为空返回 ErrInvalidName；重复定义返回 ErrDuplicate，被拒的定义不占用组件额度。
2. 探测必须挂在已定义组件上，否则返回 ErrUnknownComponent；探测类型只允许 liveness、readiness、blackbox，超时毫秒必须为正，否则返回 ErrInvalidProbe。
3. 向未定义探测上报返回 ErrUnknownProbe；同一探测同一时刻重复上报按幂等成功处理，不重复累加连续计数。
4. 上报时刻早于该探测已接受的最新时刻返回 ErrOutOfOrderSample，连续计数与最后时刻都保持不变。
5. 连续成功达到阈值才把探测判为健康，连续失败达到阈值才判为不健康；未达阈值时保持上一状态，初始状态为 unknown。
6. 组件自身状态取各探测中最差的一个，全部未知时为 unknown；状态变化写入转移历史，记录前后状态与发生时刻，从 unknown 进入具体状态同样算一次转移。
7. 探测最后一次上报距查询时刻超过该探测的超时毫秒时，健康查询把该探测按失败处理；差值正好等于超时不算过期。
8. 依赖按最差依赖聚合，必选依赖不健康时组件判为不健康；可选依赖不健康只把组件降为 degraded，不判死。
9. 依赖必须已定义且不能指向自身，否则分别返回 ErrUnknownDependency 与 ErrInvalidDependency；依赖成环时按已访问集合截断遍历，环本身不作为健康结论或永久降级的依据；依赖链深度超过上限返回 ErrLimitExceeded。
10. 抖动抑制限制单位时间内的状态翻转次数，超限的翻转延后到窗口结束再按最新样本收敛，不丢弃待定翻转。
11. 静默只抑制通知，健康计算与历史转移照常记录；静默截止时刻非正返回 ErrInvalidSilence。
12. 组件数、单组件探测数、依赖深度与历史转移条数按包内上限硬顶，超限返回 ErrLimitExceeded，历史只保留最近的记录且顺序不变；Components 返回全部组件名并按升序排列。

硬性约束：同一探测时间点只入账一次，重复与乱序上报不能改变任何计数；快照要保存组件状态、连续计数、探测最后时刻、依赖与静默截止，恢复后阈值继续生效，未达阈值的计数从断点继续累计；历史裁剪只淘汰最旧记录，剩余顺序不得打乱。

验收口径：`go test ./...` 的 15 条用例必须全过，不得修改测试、跳过或用固定输入写死；并发上报与重启恢复自行验证；只在本地实现，不提交上游。

## 运行方式

```bash
cd batch52-go-infra-sre2-01
go test ./... -count=1
```
