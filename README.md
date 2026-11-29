# batch52-go-game-av2-02 语音优先侧链闪避

模块路径 `gsb/batch52-go-game-av2-02`，包名 `task`，实现文件 `voice_priority_ducker.go`，测试位于 `tests/test_voice_priority_ducker_test.go`。

## 题面

<!-- prompt:start -->
队伍语音接入侧链闪避之后，客服记录集中在三类问题：开黑时音乐没有及时让路，队友喊话的前两个字被鼓点盖住；换人说话时音量像被拉了一下又弹回，中间还冒出一声咔哒；运维把总线数量从六条加到九条，重启后又回到旧上限，配置里加的闪避关系整条消失。落点在 gsb/batch52-go-game-av2-02 的 voice_priority_ducker.go，类型 VoicePriorityDucker，现有实现的总线图、说话者状态和增益推进都要按下面的口径调整。

调用方固定使用这些入口：NewVoicePriorityDucker(cfg Config) *VoicePriorityDucker、AddBus(id string, kind string) error、SetRoute(src, dst string, depth float64) error、Routes() []Route、OpenTalker(id string, priority int) error、CloseTalker(id string) error、SetHold(h time.Duration) error、SetLimits(l Limits) error、MuteBus(id string, muted bool) error、Gain(busID string, at int64) (float64, error)、Process(frames int) ([]GainStep, error)、Status(busID string) (BusStatus, error) 与 Snapshot() ([]byte, error) / Restore([]byte) error。

需要落实的故障与边界：

1. 总线种类只接受 voice、music、sfx、ambience；标识为空返回 ErrInvalidBusID，种类未知返回 ErrInvalidBusKind，重复标识返回 ErrBusExists。
2. 总线数、同时在线说话者数、每帧增益变化量都是硬上限，超限分别返回 ErrBusLimit、ErrTalkerLimit、ErrInvalidLimits，不许静默忽略。
3. 闪避深度必须大于零且不超过一，越界返回 ErrInvalidDepth；源或目标总线不存在返回 ErrUnknownBus。
4. 闪避关系不允许成环，新边会成环时整条拒绝并返回 ErrRouteCycle，已有关系必须原样保留，自环同样拒绝。
5. 只有优先级不低于门槛的说话者才触发闪避；低于门槛的说话者可以打开，但不改变任何总线增益。
6. 多个说话者同时在线时取最深的一档闪避，不能把几条关系相乘叠加；同一说话者重复打开返回 ErrTalkerExists，关闭未打开的说话者返回 ErrUnknownTalker。
7. 闪避按攻击、保持、释放三段推进，攻击段按每帧等步进线性下潜到目标，释放段线性回到满增益；释放前必须先走完保持时间，保持期内有新说话者进来直接续上，不重新爬升。
8. 两个说话者优先级相同时，按打开时刻较早者决定深度，另一人不额外加深。
9. 被静音的总线仍然照常计算闪避增益，只是不输出；取消静音时直接采用当前计算值，不从满增益重新开始。
10. 每帧增益变化量不得超过上限，攻击与释放都要被这个上限夹住；Gain 只能查询已经处理过的帧，查询未来帧返回 ErrFutureFrame，负帧号返回 ErrFrameUnavailable。
11. 快照要保留每条总线的当前增益、静音状态与保持计时、说话者集合和关系图，恢复后继续处理必须与未中断时给出相同的增益序列；Process 的长度必须为正，零或负数返回 ErrInvalidFrames。

硬约束：同一实例的 AddBus、SetRoute、OpenTalker、CloseTalker、SetHold、SetLimits 与 Process 共用一个写入口，读方不得看到半更新的关系图；快照必须整份原子读取，损坏载荷返回 ErrBadSnapshot 且不得破坏当前可用状态；总线、说话者与历史帧数都有硬上限。

验收：go test ./... 的 15 条用例必须全过，不得修改测试、跳过或按固定输入写死；并发说话者与重启恢复自行验证；只做本地实现。
<!-- prompt:end -->

## 运行方式

```bash
cd D:/CC-领域专项/工作区/batch52-go/batch52-go-game-av2-02
go test ./...
```
