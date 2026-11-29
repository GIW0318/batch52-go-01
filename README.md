# batch52-go-game-av2-05 瞬态保护变速拼接排期

模块路径 `gsb/batch52-go-game-av2-05`，包名 `task`，实现文件 `transient_stretch_scheduler.go`，测试位于 `tests/test_transient_stretch_scheduler_test.go`。

## 题面

<!-- prompt:start -->
赛事集锦的慢放功能上线后，音频组连着收到三类投诉：鼓点慢放之后整段发闷，军鼓的瞬态被抹成一片；解说语速在两次拉流之间突然变调，像机器人换了个音高；网络抖一下，播放器就补一段静音冒充有效样本，回放进度条跟着跳。运维还发现，连续慢放半小时后接缝处出现轻微咔哒，越到后面越明显。落点在 gsb/batch52-go-game-av2-05 的 transient_stretch_scheduler.go，类型 TransientStretchScheduler，现有排期器的窗口选择、速率推进与欠载处理都要按下面的口径重做。

调用方固定使用这些入口：NewTransientStretchScheduler(sampleRate int) *TransientStretchScheduler、SetRate(rate float64) error、Push(in []float32) error、Pull(out []float32) (int, error)、SetWindow(ms int) error、SetTransientSensitivity(v float64) error、Flush() error、Latency() int、Reset() error、Stats() Stats、Snapshot() ([]byte, error) 与 Restore([]byte) error。采样率在构造时固定，窗口按毫秒换算成整数样本。

需要落实的故障与边界：

1. 速率只接受 0.5 到 2.0，越界返回 ErrRateOutOfRange；速率变化要走斜坡，不能在两次 Pull 之间突变。
2. 分析窗只接受 5 到 100 毫秒，越界返回 ErrInvalidWindow；Latency 返回当前窗长换算出的样本数。
3. 瞬态灵敏度只接受 0 到 1，越界返回 ErrInvalidSensitivity。
4. Push 空块返回 ErrEmptyInput；内部缓冲上限为一百零四万八千五百七十六个样本，超限返回 ErrInputOverflow，且不得覆盖已经缓冲的数据。
5. Pull 的输出长度为 0 返回 ErrInvalidOutput；输入不足时返回实际产出的样本数并给出 ErrUnderrun，未产出的部分不得写零冒充有效样本，欠载次数单独累计。
6. 速率恰好为 1.0 时走直通路径，不引入分析窗延迟，Latency 为零，Push 进来的样本按原顺序原样输出。
7. 输出按整数窗分段，每段长度等于当前窗长的样本数，首段要凑满一个窗才产出；变速只改变输出样本数不改变音高，接缝处按采样级相位对齐，长时间运行累计误差不得超过一个采样。
8. 瞬态附近要缩小窗长并禁用跨瞬态拼接；检测阈值附近按滞回判定，连续两窗都超过阈值才切换到短窗。
9. Flush 只输出已经缓冲的尾部，不补齐到整窗长度，输出量与欠载计数分开返回，不允许用静音填满剩余窗口。
10. 窗长、速率范围、内部缓冲与输出队列都是硬上限，任何一项超限都按错误返回，不能静默截断。
11. Reset 清空输入缓冲、重叠区与全部计数，但保留速率与窗长；快照要保留重叠区尾部样本、采样级相位、速率斜坡进度与计数，恢复后继续 Pull 的输出必须与未中断时逐样本一致。

硬约束：同一实例的 Push、Pull、SetRate、SetWindow、Flush 与 Reset 共用一个写入口，读方不得看到半填充的窗口；快照必须整份原子读取，损坏载荷返回 ErrBadSnapshot 且不得破坏当前可用状态；内部缓冲与输出队列都有硬上限。

验收：go test ./... 的 15 条用例必须全过，不得修改测试、跳过或按固定输入写死；长时间运行与重启恢复自行验证；只做本地实现。
<!-- prompt:end -->

## 运行方式

```bash
cd D:/CC-领域专项/工作区/batch52-go/batch52-go-game-av2-05
go test ./...
```
