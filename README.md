# batch52-go-game-other2-01

## 题面

音游新曲上线后客服台收到成串回放质疑：同一段长按，有人明明按住了却被判漏击，有人提前松手反而拿到全额分数；跨区玩家反馈同一谱面在高延迟机器上偏后，低延迟机器上又偏前；还有玩家连点两下同一音符，结算里出现两次判定，连击数直接翻倍。一次热更新重启后，进行中的判定记录全部归零，排行榜与回放对不上。请在模块 `gsb/batch52-go-game-other2-01` 的 `rhythm_judge_pipeline.go` 中补全 `RhythmJudge`，包名 `task`，测试经 `gsb/batch52-go-game-other2-01` 导入。

关键签名：

```go
NewRhythmJudge() *RhythmJudge
LoadChart(chart Chart) error
SetOffset(ms int) error
Press(lane int, at int64) error
Release(lane int, at int64) error
Tick(now int64) ([]Judgement, error)
SetWindows(w Windows) error
Combo() (int, int)
Result() (Score, error)
Reset() error
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `LoadChart` 只接受一到八条轨道、数量不超过 `MaxChartNotes` 的谱面；音符轨道越界返回 `ErrInvalidLane`，时刻为负或长按时长不为正返回 `ErrInvalidNote`；被拒绝的谱面不得替换当前谱面。
2. `SetOffset` 只接受正负 `MaxOffsetMS` 以内的毫秒值，越界返回 `ErrOffsetRange`；校准只从输入时刻里扣减，谱面上的音符时刻始终保持不变。
3. `SetWindows` 要求完美窗、良好窗、命中窗严格递增且都大于零，否则返回 `ErrBadWindows`；窗口按整数毫秒比较，判定不得经过浮点换算。
4. `Press` 在同轨道上取最早一个尚未结算、且校准后偏差落在命中窗内的音符；偏差在完美窗内记完美，在良好窗内记良好，在命中窗内记命中；恰好落在两档交界上的偏差归入较宽的一档，不得因换算误差落到更严的一档；同一个音符无论被按多少次都只结算一次。判定里的 `Delta` 是校准后输入时刻与音符时刻之差，`At` 是校准后输入时刻，`Head` 标记头判；没有落进任何音符的按下不改动音符状态，音符仍按过期产出漏击。
5. 长按音符按下时先给头判，松开时刻与音符尾时刻比较后给尾判；中途提前松开不产生尾判，只清零当前连击并保留已经发出的头判；提前松开后立刻重按也不会让该音符复活，重按只对后续音符有效。
6. 没有任何输入的音符在过期后的第一次 `Tick` 产出漏击，同一个音符只产出一次；漏击不增加连击。
7. `Tick` 产出的判定按音符时刻升序排列，头判排在同时刻尾判之前；输入队列按时间戳而不是到达顺序参与对齐，队列上限为 `MaxQueueSize`，超出返回 `ErrQueueFull`。
8. 校准偏移为负时允许输入时刻早于音符时刻，但不得早于最早判定窗，超出部分按无输入处理。
9. `Combo` 返回当前连击与历史最高连击；完美、良好、命中都增加连击，漏击和提前松开清零当前连击；`Result` 汇总四档计数与总数，谱面未装载时返回 `ErrChartNotLoaded`。
10. `Reset` 清空判定进度、队列与连击，但保留已装载谱面、窗口与校准值，重置后可立即重开同一首曲子。
11. `Snapshot` 原子地覆盖谱面、校准值、窗口、每个音符的结算状态、活动长按、待发判定队列和连击；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。
12. `Press`、`Release`、`Tick` 与 `Result` 共用同一临界区；同一音符的并发按下只能产生一次判定，快照读取不得看到半更新状态。

硬约束：判定队列与谱面音符数是硬上限；输入对齐、判定产出与快照读取共用临界区；重启后按快照恢复必须能继续结算，不得重放已经发出的判定；快照要么全成要么全不成。

验收：在包目录执行 `go test ./...`，全部 15 条用例必须通过；不得改动用例、跳过或按固定时间戳写死结果；并发按下与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-other2-01`，包名 `task`，实现文件 `rhythm_judge_pipeline.go`。
