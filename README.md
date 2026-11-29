# batch52-go-infra-sre-01 / counter_rate_roller

模块路径：`gsb/batch52-go-infra-sre-01`
包名：`task`
实现文件：`counter_rate_roller.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre-01` 导入实现）

## 题面

凌晨的容量评审会上，值班同学把两张监控截图并排放在桌上：同一块数据盘的写入速率，按五分钟窗口算和按一小时窗口算差了将近一倍，可两张图用的明明是同一份采集数据；更奇怪的是进程重启归零的那一分钟，速率图先出现一个深坑，紧接着又冒出一个不该有的尖峰，容量规划据此多申请了一批磁盘。追查下来，采集侧只是把原始样本按到达顺序塞进时间线，计算侧默认样本永远单调递增、分母就是传入的窗口长度，重启、乱序回传与采集中断都没有人处理，序列也没有任何数量约束。修复落在模块 gsb/batch52-go-infra-sre-01 的 counter_rate_roller.go，包名为 task，类型 CounterRateRoller，测试经 gsb/batch52-go-infra-sre-01 导入。

关键方法签名保持如下：

NewCounterRateRoller(staleAfter time.Duration) *CounterRateRoller
Declare(series string, labels map[string]string) error
Observe(series string, at time.Time, value float64) error
Rate(series string, window time.Duration) (float64, bool)
Increase(series string, window time.Duration) (float64, bool)
MarkStale(series string, at time.Time) error
Series() []string
SetMaxSeries(n int) error
SetStaleAfter(d time.Duration) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 序列名去掉首尾空白后为空时拒绝注册并返回 ErrInvalidSeries；标签键或标签值为空白返回 ErrInvalidLabels，被拒的注册不得占用序列额度。
2. 同一序列重复注册且标签集合完全一致按幂等成功，标签键的书写顺序不影响判定；同名序列带不同标签返回 ErrSeriesConflict，原有登记保持不变。
3. 未注册的序列上报返回 ErrUnknownSeries；样本值为 NaN、正负无穷或负数返回 ErrInvalidSample，且不进入样本计数。
4. 样本时间必须严格晚于该序列上一个已接受样本，时间回退或与上一刻相同的样本静默丢弃，计入 Stats 的丢弃数，不改变任何基准。
5. 新值小于前值时判定为一次重置，重置次数累加到 Stats，重置前后的差值不得以负数形式进入增量。
6. 速率以窗口内首末有效样本的实际时间跨度作分母，不能用调用方传入的名义窗口长度；窗口从该序列最新样本时刻向前截取，边界上的样本算在窗口内。
7. 窗口内有效样本不足两个时不给值，调用方拿到的是无值标记，不得用零值冒充。
8. 过期标记切断前后样本的差分关系，标记之前的样本不再参与其后的速率与增量计算，标记后的第一个样本只作为新的起点。
9. MarkStale 对未知序列返回 ErrUnknownSeries，标记时刻早于最后一个样本时刻返回 ErrStaleBackwards，成功时累加过期标记数。
10. 序列总数受 SetMaxSeries 硬顶约束，超限注册返回 ErrSeriesLimit，不得淘汰已有序列来腾位；SetMaxSeries 收到非正数返回 ErrInvalidLimit，SetStaleAfter 收到非正值返回 ErrInvalidStale。
11. Series 按名字升序返回全部序列；Stats 汇总序列数、样本数、丢弃数、重置数与过期标记数；Snapshot 覆盖序列定义、样本与全部计数，Restore 整份替换，载荷损坏返回 ErrBadSnapshot 且不得破坏当前可用状态。

硬性约束：上报、注册、过期标记与统计共用同一临界区，多路采集协程并发上报同一序列时丢弃与接受必须自洽，不得出现半条样本或计数漂移；快照必须原子读取，恢复要么全成要么全不成，重启后序列定义、样本跨度与重置计数都要还在；序列总数与单序列样本的窗口跨度都是硬边界，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
