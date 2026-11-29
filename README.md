# batch52-go-game-dev-03

模块路径：`gsb/batch52-go-game-dev-03`
包名：`task`
实现文件：`keystone_run_tracker.go`
测试目录：`tests/`

## 题面


钥石赛季结算上线后，队伍打完秘境却发现钥石层数没有变化，有人连打三次限时仍然停在原层；另一批队伍在最低层反复失败，钥石既没有标记耗尽也没有释放，队伍无法开下一把；每周宝库开箱时，同一个成员在不同周的信用串到了一起，客服对着通关记录也对不上。请在模块 `gsb/batch52-go-game-dev-03` 的 `keystone_run_tracker.go` 中修复 `KeystoneRunTracker`，包名 `task`，测试经 `gsb/batch52-go-game-dev-03` 导入。

关键签名：NewKeystoneRunTracker(cfg KeystoneConfig) *KeystoneRunTracker；SetKey(teamID string, level int) error；StartRun(runID, teamID string, members []string, startedAt time.Time, timeLimit time.Duration) (Run, error)；AddAffix(runID, affix string) error；RemoveAffix(runID, affix string) error；LeaveRun(runID, memberID string) error；CompleteRun(runID string, finishedAt time.Time) (RunResult, error)；AbandonRun(runID string) error；TimeRemaining(runID string, at time.Time) time.Duration；KeyLevel(teamID string) int；Depleted(teamID string) bool；MemberBest(teamID, memberID string) int；VaultCredit(teamID, memberID string, week int) int；ResetWeek(week int) int；Snapshot() ([]byte, error)；Restore(data []byte) error。

行为要求：
1. `SetKey` 的队伍号为空返回 `ErrInvalidTeam`，层数低于下限或高于上限返回 `ErrInvalidLevel`；队伍正在跑钥石时改层返回 `ErrTeamBusy`。
2. `StartRun` 要求队伍已有钥石，否则返回 `ErrNoKeystone`；成员列表为空或有空白成员返回 `ErrInvalidMember`；时限非正返回 `ErrInvalidDuration`；同一队伍同时只能有一把钥石，第二次开局返回 `ErrTeamBusy`。
3. 每把钥石最多挂 `MaxAffixes` 个词缀；词缀为空返回 `ErrInvalidAffix`，重复挂同一词缀返回 `ErrDuplicateAffix`，超上限返回 `ErrAffixLimit`；已结算的对局不能再加词缀，返回 `ErrRunSettled`。
4. 每个 runID 只能登记一次，复用返回 `ErrRunExists`；查询不存在的对局返回 `ErrRunNotFound`；开跑与结算都带显式时刻，结算时刻早于开跑时刻返回 `ErrInvalidTime`。
5. `TimeRemaining` 等于时限减去已消耗时间，结果小于零时归零；未知对局返回零。
6. 限时达成时钥石升一层，最高不超过上限，并清除耗尽标记；超时失败时高于最低层的降一层。
7. 已在最低层再失败时层数保持最低层并标记耗尽，之后继续失败只保留耗尽标记，不再往下降层。
8. `CompleteRun` 对同一 runID 只结算一次，重复提交返回同一份结果并把 `AlreadySettled` 置真，层数、宝库信用与耗尽状态都不得二次变化。
9. 每次完成的对局给全部报名成员各记一份当周宝库信用，信用层级取本次通关层数；中途退出的成员拿不到个人最高层记录，但宝库信用照发；每人每周信用数受 `VaultSlots` 硬顶约束。
10. `AbandonRun` 只允许对进行中的对局调用，放弃不改变钥石层数、不产生宝库信用，并释放队伍占用；已结算的对局再次放弃或结算返回 `ErrRunSettled`。
11. `ResetWeek` 把上一周开跑、仍未结算的对局整批作废并返回数量，同时记下作废原因；作废不改变钥石层数；重置时刻之前已开跑、重置之后才提交的对局仍按开跑那一周记账。
12. `Snapshot` 与 `Restore` 覆盖钥石层数、耗尽标记、进行中对局、词缀、已结算结果、每周宝库信用、个人最高层与作废原因；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前台账。

硬约束：同一队伍的钥石开局、结算、放弃与重置必须在同一临界区完成，并发提交同一 runID 只能有一个生效；快照读取不得看到半更新的对局表；词缀数量与每周宝库槽位都是硬上限；重启恢复后时限按原开跑时刻继续计算，不得把进行中当成新局重算。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发结算与跨周重置请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
