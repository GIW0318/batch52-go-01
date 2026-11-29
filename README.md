# batch52-go-infra-sre2-03 / alert_storm_grouper

模块路径：`gsb/batch52-go-infra-sre2-03`
包名：`task`
实现文件：`alert_storm_grouper.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre2-03` 导入实现）

## 题面

值班群在故障高峰期被同一条告警刷了几百条：同一台机器、同一个错误码，只是每次的告警编号不同，通知系统就当成新事件逐条推送；等有人手动把这条告警压下去，恢复消息又发了十几遍，值班同学以为故障反复了三次；更糟的是某个下游服务的告警被上游父告警压住，父告警一直没恢复，真正需要处理的子告警从头到尾没露过面。回看实现，聚合只按告警编号去重，指纹里没有服务、错误类型和标签，窗口到期后没有统一的汇总出口，恢复状态也没有任何水位控制。修复落在模块 gsb/batch52-go-infra-sre2-03 的 alert_storm_grouper.go，包名为 task，类型为 AlertStormGrouper，测试经 gsb/batch52-go-infra-sre2-03 导入。

关键方法签名保持如下：

NewAlertStormGrouper() *AlertStormGrouper
Ingest(alert Alert) (Group, error)
Group(id string) (Group, error)
Suppress(id, reason string, until int64) error
Resolve(id string) error
Flush(at int64) ([]Notification, error)
SetPolicy(policy Policy) error
Groups() []string
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 服务名或错误类型去掉首尾空白后为空返回 ErrInvalidAlert，上报时刻为负也返回 ErrInvalidAlert。
2. 标签键或标签值为空白返回 ErrInvalidLabels；标签个数超过策略上限返回 ErrLimitExceeded，被拒的告警不计入任何组。
3. 指纹由服务、错误类型与排序后的标签键值共同决定，标签书写顺序不同但内容相同的告警归入同一组，组标识在同一窗口内保持不变。
4. 指纹相同且仍然落在聚合窗口内的告警只累加计数并更新末次时刻，首次时刻保持不变；窗口从该组第一条告警起算，间隔恰好等于窗口长度仍算窗口内。
5. 窗口已过或组已恢复时再来同指纹告警，按新的一代建组，新组从第一条重新计数，旧组的计数与时刻不再变化。
6. 聚合窗口到期后（到期时刻含边界）Flush 输出汇总通知，内容含组标识、告警条数与该次刷新的时刻；未到期的组不产出通知，多条通知按首次时刻升序排列。
7. 父子告警按依赖关系抑制，父告警未恢复时子告警不单独通知；父告警恢复后才允许子告警进入汇总。
8. 恢复通知只发一次，重复 Flush 不重复发送已经通知过的组，通知水位要随组状态一起持久化。
9. 手动抑制带原因与截止时刻，原因为空白或截止时刻非正返回 ErrInvalidSuppress；手动抑制到期自动解除，不需要额外调用。
10. 同一指纹的并发写入按原子计数，计数与首末时刻不会出现半更新；Flush 只取已到期且未通知的组。
11. 组数、单组告警数与标签数按策略上限硬顶，超限返回 ErrLimitExceeded，不得静默淘汰已有组；Groups 返回全部组标识并按升序排列。
12. 快照保存组、计数、抑制状态与通知水位，恢复后不重复发送已通知的组，未知组标识统一返回 ErrUnknownGroup；载荷损坏返回 ErrBadSnapshot。

硬性约束：同一指纹的并发上报必须原子累加，不能丢计数也不能重复计数；快照恢复后的组标识与通知水位必须保持连续，已发送的汇总与恢复不得二次发送；组数与单组条数是硬顶，超限当场拒绝而不是覆盖旧数据。

验收口径：`go test ./...` 的 15 条用例必须全过，不得修改测试、跳过或用固定输入写死；并发上报与重启恢复自行验证；只在本地实现，不提交上游。

## 运行方式

```bash
cd batch52-go-infra-sre2-03
go test ./... -count=1
```
