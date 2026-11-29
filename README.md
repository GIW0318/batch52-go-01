# batch52-go-game-dev-05

模块路径：`gsb/batch52-go-game-dev-05`
包名：`task`
实现文件：`loot_council_vote.go`
测试目录：`tests/`

## 题面


团队拾取改成出价表决后，分配纠纷反而更多：同一件掉落被团长开了两次，第二次直接覆盖了已经确认的结果；关闭窗口后有人在频道里补了一句出价，系统居然把装备改判给他；顺延到最后一个候选人都放弃时，掉落既没有进待定池也没有回到团长手里，整件装备就此消失。请在模块 `gsb/batch52-go-game-dev-05` 的 `loot_council_vote.go` 中修复 `LootCouncilVote`，包名 `task`，测试经 `gsb/batch52-go-game-dev-05` 导入。

关键签名：NewLootCouncilVote(cfg CouncilConfig) *LootCouncilVote；OpenItem(itemID, leaderID string, at time.Time) (ItemState, error)；Bid(itemID, memberID string, amount int, reason string, at time.Time) (Bid, error)；CloseItem(itemID string, at time.Time) (Award, error)；Accept(itemID, memberID string, at time.Time) (Award, error)；Decline(itemID, memberID string, at time.Time) (Award, error)；Forfeit(itemID, memberID string, at time.Time) error；Assign(itemID, leaderID, memberID string, at time.Time) (Award, error)；ExpirePending(at time.Time) int；History(itemID string) []BidView；PendingAward(itemID string) (Award, bool)；SetAttendance(memberID string, weight int) error；WeeklyWins(memberID string) int；Snapshot() ([]byte, error)；Restore(data []byte) error。

行为要求：
1. `OpenItem` 只允许配置里的团长调用，其他人返回 `ErrNotLeader`；掉落号为空返回 `ErrInvalidItem`；同一掉落被重复登记时视为同一次表决，已经关闭的直接返回原结果，不得重新开始收价。
2. `Bid` 要求掉落已登记且仍在收价，对不存在的掉落返回 `ErrItemNotFound`，已关闭返回 `ErrItemClosed`；成员号为空返回 `ErrInvalidMember`，未登记出勤返回 `ErrUnknownMember`，出价非正返回 `ErrInvalidAmount`。
3. 每件掉落最多接受 `MaxBidsPerItem` 名不同成员出价，超出返回 `ErrBidLimit`；同一成员重复出价不占新名额，以关闭前最后一次为准，历史按成员去重只保留最后一次出价。
4. 窗口关闭后才到达的出价只作为备注保留，标记为迟到并计入历史，但绝不参与裁决，也不改变已经产生的胜者。
5. `CloseItem` 按出勤权重降序、本周已得件数升序、出价降序、成员登记序号升序做全序裁决；相同输入必须得到相同胜者，成员序号是最终 tie-break。
6. 没有任何有效出价时关闭返回 `ErrNoCandidates`，掉落保持收价状态，之后仍可继续出价并再次关闭。
7. 关闭成功后生成待确认裁决，胜者、排名与截止时刻一并记录，`PendingAward` 返回当前待确认项；确认期长度由配置的 `AwardTTL` 决定。
8. `Accept` 只接受当前待确认胜者在截止时刻之前确认，确认后本周已得件数加一、待确认项清空；非胜者返回 `ErrNotWinner`，超时返回 `ErrAwardExpired`。
9. `Decline` 由当前胜者调用，放弃后按裁决顺序顺延给下一位尚未放弃或弃权的候选；被跳过的成员不再被提名，放弃本身不计入本周已得件数。
10. `Forfeit` 对已确认的胜者生效，要回滚此前累加的本周已得件数，并把掉落顺延给下一位候选；对当前待确认胜者调用等同于放弃，同样把该成员永久排除。
11. 全部候选都放弃或弃权时，掉落进入待定池，由团长用 `Assign` 指派，指派不消耗额外件数；非团长指派返回 `ErrNotLeader`，已指派过的掉落再次指派返回 `ErrNotWinner`。
12. `ExpirePending` 扫描超过截止时刻的待确认裁决并自动顺延，顺延时要跳过已经放弃或弃权的成员，返回本次顺延的数量；`Snapshot` 与 `Restore` 覆盖掉落、出价、迟到备注、出勤权重、本周已得件数、待确认截止时刻与待定池，载荷损坏返回 `ErrBadSnapshot`。

硬约束：同一掉落的出价、关闭、确认、放弃与指派必须串行化，关闭与确认竞争时只能有一个状态生效；裁决顺序不得依赖 map 遍历或到达顺序；待确认截止时刻与出价名额都是硬上限；快照必须原子读取，恢复后待确认项仍按原截止时刻判断。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发出价与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
