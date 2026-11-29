# batch52-go-game-dev-02

模块路径：`gsb/batch52-go-game-dev-02`
包名：`task`
实现文件：`reputation_ledger.go`
测试目录：`tests/`

## 题面


阵营声望面板改版后，玩家发现同一趟任务链在不同来源下反复加分：击杀与任务各记一次，第二天再上线又拿了一份额度外的代币；重复提交的事件在滚动日后被当成新事件，一天内刷出三次声望。另一批玩家则相反，长期不做某类内容后声望被一次扣空，客服复算不出阶梯衰减的账。请在模块 `gsb/batch52-go-game-dev-02` 的 `reputation_ledger.go` 中修复 `ReputationLedger`，包名 `task`，测试经 `gsb/batch52-go-game-dev-02` 导入。

关键签名：NewReputationLedger(cfg LedgerConfig) *ReputationLedger；SetDailyCap(faction string, class SourceClass, cap int64) error；SetConversion(faction string, class SourceClass, rate int64) error；SetDecaySchedule(faction string, steps []int64) error；SetTiers(faction string, thresholds []int64) error；AddGain(playerID, faction string, class SourceClass, amount int64, eventID string, day int) (GainResult, error)；Balance(playerID, faction string) int64；TokenBalance(playerID string) int64；TierOf(playerID, faction string) int；Buckets(playerID, faction string) []BucketView；ApplyDecay(day int) int；Rollover(day int) error；Snapshot() ([]byte, error)；Restore(data []byte) error。

行为要求：
1. `SetDailyCap` 的阵营号为空返回 `ErrInvalidFaction`，来源类别不认识返回 `ErrInvalidSource`，额度为负返回 `ErrInvalidCap`；只有登记过的阵营才能加声望，否则返回 `ErrInvalidFaction`。
2. `SetConversion` 与 `SetDecaySchedule` 同样只接受登记过的阵营；折算率为零或负返回 `ErrInvalidRate`。
3. `AddGain` 的玩家号为空返回 `ErrInvalidPlayer`，数量非正返回 `ErrInvalidAmount`，自然日小于该玩家该阵营已处理的最大日返回 `ErrDayBackwards`。
4. 每日额度按阵营、来源类别与自然日三者计数：先领取当日剩余额度得到 `Applied`，超出部分记为 `Converted`，再按该来源的折算率做整数除法得到 `Tokens`，余数丢弃；余额只增加 `Applied`。
5. 同一玩家同一阵营同一来源的同一事件号只生效一次，重复上报返回 `Duplicate` 且 `Applied` 为零；同一事件号换到另一个来源类别下出现不算重复。
6. `Balance` 汇总该玩家该阵营全部来源桶的余额，历史桶也算在内；`TokenBalance` 按玩家跨阵营汇总代币。
7. `SetTiers` 的阈值必须严格递增，否则返回 `ErrInvalidTier`；`TierOf` 返回已经达到的阈值个数；层级只升不降，衰减之后已达成层级不得回落。
8. `AddGain` 的 `CrossedTiers` 按升序返回本次新跨过的全部阈值，一次跨过几个就返回几个，没有跨过时返回空。
9. `ApplyDecay` 按天推进：一个来源桶连续未获取的天数决定阶梯档位，天数越长扣得越多，档位封顶取最后一档；同一天重复调用返回零；返回本次所有阵营的扣减总量。
10. 每个玩家每个阵营最多保留 `MaxSourceBuckets` 个活跃来源桶；出现新来源时把最久未获取的活跃桶合并进历史桶，历史桶余额累加且不占活跃桶额度。
11. `Rollover` 只推进自然日，并拒绝把日期往回调；同一天重复推进只生效一次，衰减分页进度必须按天保留，恢复后不得重复扣减。
12. `SetFactionOnline` 把阵营下线后拒绝新增声望并冻结其历史桶，下线期间不再扣减；重新上线不得补发下线期间错过的每日额度。

硬约束：单玩家的额度、去重表与桶合并必须串行化，不同玩家之间要能并行；`Balance` 与 `Snapshot` 读取时不得看到半更新的桶表；事件去重表与来源桶数量都是硬上限，不能靠无限追加绕过；快照必须覆盖额度用量、代币余额、层级高水位、衰减进度与去重记录，恢复后继续累加而不是重算。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发加分与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
