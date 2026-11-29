# batch52-go-game-other-03

模块路径：`gsb/batch52-go-game-other-03`
包名：`task`
实现文件：`commendation_ledger.go`
类型：`CommendationLedger`

## 题面

赛后点赞礼包发放后，客服收到两类工单：同一个人一天内被反复点赞却只该算一次，另一些人互相点赞刷等级；还有玩家在结算已经封盘后仍能撤销点赞，荣誉等级被反复推高。运营复盘时发现同一场比赛里两个人几乎同时点了对方，系统把两边都记成了有效点赞，排行榜当晚就出现异常名次，客服只能手工回滚榜单，第二天又会复现。请修 gsb/batch52-go-game-other-03 的 commendation_ledger.go，类型 CommendationLedger，目前点赞计数、封存、衰减与等级推进都没有落地。

公开入口：NewCommendationLedger(LedgerConfig) *CommendationLedger；OpenMatch(string, []string) error；CloseMatch(string) error；Commend(string, string, string, time.Time) (CommendResult, error)；Revoke(string, string, string) (RevokeResult, error)；Score(string) int；Level(string) int；Tick(time.Time) int；Block(string, time.Time) int；Stats(string) PlayerStats；Snapshot() ([]byte, error)；Restore([]byte) error。结果结构里的 Counted、Duplicate、ThankValue、Revoked 与 Score 都要按实际填写，Stats 要能看到积分、等级、当日获得、计分总数与感谢值。

要落实的行为：1) 重复开赛报 ErrMatchExists，名单为空或重复报 ErrInvalidPlayers，未知比赛报 ErrMatchNotFound；自赞报 ErrSelfCommend，点赞双方必须都在名单内，否则报 ErrNotParticipant；同一场比赛内反向点赞已存在时报 ErrMutualCommend，跨场不判互赞；2) 每人每场可给出的点赞数达到 PerMatchGivenLimit 后再给报 ErrCommendLimit；3) 同一对玩家在 CooldownWindow 内重复点赞只计一次，结果标 Duplicate 不报错，超出窗口可重新计分；4) 比赛封存后任何撤销报 ErrMatchSealed，封存前撤销要回退积分与计数，找不到记录报 ErrCommendNotFound，点赞记录按比赛、发出者、接收者三元组定位，撤销必须精确指到那一条；5) 每人每日计分点赞达到 DailyReceivedLimit 后，新增的不再计分，转为感谢值，等级不推进；6) 荣誉等级等于已达到的阈值个数且只升不降，阈值按 LevelThresholds 判定，衰减只扣积分不回收等级；7) 首次 Tick 只建立衰减游标并返回零，同一衰减周期内重复 Tick 不二次衰减，跨周期才按 DecayNumerator 与 DecayDenominator 比例扣减，Tick 返回本次实际衰减的玩家数；8) 举报成立时按 BlockDeductPercent 扣减当前积分并返回实际扣减量，等级不回退；9) 快照保存封存记录、积分、峰值与衰减游标，恢复后重复 Tick 不得二次衰减；10) 同一天跨多场比赛对同一玩家点赞，只有第一次计入每日上限，其余标记为重复；11) 撤销点赞后要重新评估互赞关系，可能连带撤销对向那次点赞；12) 等级一次跨过多个阈值时返回全部新等级，中间等级不补发奖励。

硬约束：OpenMatch、Commend、Revoke、Tick 会被多个结算协程并发调用，同一场比赛的点赞记录必须串行结算，不同比赛的累计互不覆盖；重复提交同一条点赞或撤销只能产生一次效果。快照恢复后封存状态与衰减游标必须与中断前一致；同一玩家跨比赛的累计不能因为并发结算而丢失，Tick 与 Commend 同时发生时按先完成的结算为准。每人每场的给出上限与每日获得上限都是硬边界。

验收以 go test ./... 的 15 条用例全过为准；测试文件不得改动、不得跳过、不得按固定输入返回常量；并发点赞与恢复后衰减请自行验证。所有时间判断以传入的时间戳为准，不读取系统时钟。只做本地实现。

## 运行方式

在本题包目录下执行：

```bash
go build ./...
go vet ./...
go test ./... -count=1
```

测试文件位于 `tests/test_commendation_ledger_test.go`，共 15 个用例。

也可以单独运行某个用例：

```bash
go test ./tests -run TestXxx -count=1 -v
```
