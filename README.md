# batch52-go-game-av-01

- 模块路径：`gsb/batch52-go-game-av-01`
- 包名：`task`
- 实现文件：`time_stretch_scheduler.go`
- 类型：`TimeStretchScheduler`

## 题面

版本更新后，游戏里的音乐在加速到两倍速时突然变调，减速到半速又拖出金属尾音；同一首循环曲播放一个多小时后，鼓点比动画晚了一小截，越听越明显。定位到 gsb/batch52-go-game-av-01 的 time_stretch_scheduler.go，请修好 TimeStretchScheduler。公开签名保持不变：NewTimeStretchScheduler(SchedulerConfig) (*TimeStretchScheduler, error)、SetRate(float64) error、Rate() float64、Push([]float64) error、Pull(int) []float64、Pending() int、SetAnchor(int, int, bool) error、AnchorOutput(int) (int, bool)、Seek(float64) error、Reset()、Stats() SchedulerStats、Snapshot() ([]byte, error)、Restore([]byte) error，另外提供 AlignOffset([]float64, []float64, int) (int, error) 用于挑选拼接偏移。

现象与必须落到的行为：

1. 窗口长度、重叠样本、搜索半径、输出缓冲上限、窗数上限任一项非法，构造整份拒绝；重叠样本必须小于半个窗，窗长减去重叠就是每窗推进的整数跳距。
2. 速率只允许四分之一到四倍，越界返回错误且不改变当前速率；默认速率是一。
3. 每完成一个分析窗，输出恰好一个跳距的样本；重叠区第 j 个样本按权重 (j+1)/(重叠数+1) 与前一段输出的尾部线性混合，第一个窗没有前段时直接取本窗样本。
4. 第 k 个窗的输入起点等于 round(k×跳距×速率)，小数余量逐窗补偿；任一窗起点与理想位置的偏差不超过一个样本，统计里的最大偏差要如实记录；已消费样本数取最后一窗起点加窗长，已产出样本数等于窗数乘跳距。
5. 拼接点在搜索半径内取互相关最大的整数偏移，平局取更靠近中心者，仍然相同取较小偏移；半径非法或任一侧为空都要报错。
6. 输出缓冲超过上限时按最旧丢弃，丢弃数量累加，Pending 只报告还留在缓冲里的真实样本。
7. 已完成窗数超过上限时，这一批 Push 整次拒绝，缓冲与计数保持原样，不允许先写入再截断。
8. 锚点位置为负要拒绝，同一编号重复登记要拒绝，查询未知锚点返回不存在。
9. 标记为循环的锚点在输出越过它之后，下一窗输入起点对齐到 round(锚点位置×速率)，补偿次数累加，后续窗从对齐后的位置继续推进，同一个锚点只补偿一次。
10. Seek 的落点必须落在零到已写入样本之间，否则拒绝；合法 Seek 清空输出缓冲、窗计数与偏差统计，从新落点重新推进。
11. 窗中途调整速率时，本窗仍按旧速率完成，新速率从下一个窗开始生效；Seek 落在非整数样本位置时按插值对齐起点，落点之前的重叠样本不再参与混合。
12. 输入不足一个完整窗时输出用静音占位补齐，Pull 请求多少就返回多少样本，缺少的部分补零而不是重复最后一帧。

硬约束：Push 与 Pull 会被音频线程和网络线程并发调用，同一份状态不能出现撕裂；输出缓冲与窗数都是硬顶，超限只能丢弃最旧或整批拒绝，不能悄悄扩容；快照要保存重叠样本、锚点、缓冲与全部计数，恢复后从断点继续拼接而不是从头重新起播。累计播放一小时量级后，节拍锚点与理想位置的相位差不得超出上面规定的偏差范围。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发与重启恢复自己构造场景验证；只做本地实现，不改动其它包。

## 运行方式

```
cd batch52-go-game-av-01
go test ./...
```

测试位于 `tests/test_time_stretch_scheduler_test.go`，以 `impl "gsb/batch52-go-game-av-01"` 的方式导入本模块。
