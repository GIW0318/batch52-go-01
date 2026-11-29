新阵营资料片上线当天，声望面板的投诉集中爆发：同一批玩家刷同样的副本，等级高的反而涨得比等级低的还快；有玩家把当日上限刷满后，第二天上线只做了一次任务就再次被截断，客服查流水发现前一天的溢出量被偷偷记到了新的一天；还有玩家兑换坐骑之后，累计声望掉回上一档，阵营军需官直接拒绝他购买下一件装备。请在模块 `gsb/batch52-go-game-dev2-02` 的 `faction_reputation_ledger.go` 中修好 `FactionReputationLedger`，包名 `task`，测试经 `gsb/batch52-go-game-dev2-02` 导入。

关键签名：

```go
NewFactionReputationLedger(cfg LedgerConfig) *FactionReputationLedger
SetNow(now time.Time)
SetLevel(accountID, charID string, level int) error
SetFactionLevel(factionID string, level int) error
Gain(accountID, factionID string, source Source, amount int64) (Result, error)
GainAs(accountID, charID, factionID string, source Source, amount int64) (Result, error)
SetTier(factionID string, tiers []Tier) error
TierOf(accountID, factionID string) (Tier, int64, error)
SetDailyCap(factionID string, cap int64) error
Share(accountID string, enabled bool) error
Decay(factionID string, at time.Time) (int64, error)
Buy(accountID, factionID, itemID string, cost int64) error
Explain(accountID, factionID string) (Breakdown, error)
CharReputation(accountID, charID, factionID string) (int64, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 增益先乘来源系数，系数以万分比表示，一万等于原值；再按角色等级与阵营等级的差递减，每高一级扣固定百分比，等级不高于阵营等级时不做惩罚。
2. 等级差超过配置跨度后本次增益折算为零，但仍要写一条零值流水用于审计，不能直接丢弃这次调用。
3. 折算后的数值再受该阵营当日上限截断，超出部分直接丢弃，不得结转到次日；上限为零表示不限制。
4. 当日累计按服务器时区的日期归属，跨日后的第一次增益从零开始；`Decay` 按传入时刻滚动日切，返回被重置的账号桶数量。
5. 等级档表必须从零门槛开始、门槛严格递增、名称非空且不重复，否则返回 `ErrInvalidTier`；`TierOf` 返回当前档位与累计声望。
6. 声望分累计值与可兑换余额两部分，`Gain` 同时增加两者；`Buy` 只扣余额、记录物品用途，累计值不变，因此档位不会因为兑换而下降。
7. 兑换扣减不受每日上限约束，但扣完后的余额不得低于当前档位门槛：先校验余额是否足够，余额不足返回 `ErrInsufficientBalance`；余额足够再校验档位下限，低于下限返回 `ErrTierFloor`。
8. 跨角色共享默认开启，同一账号下各角色的新增益汇总到账号；关闭共享后各角色保留各自历史，账号总览仍展示各角色之和，个人页只显示本角色，`CharReputation` 返回该角色自己的累计。
9. 账号、角色、阵营标识为空或非法分别返回 `ErrInvalidAccount`、`ErrInvalidChar`、`ErrInvalidFaction`；阵营未注册返回 `ErrFactionNotFound`。
10. 增益金额必须为正，否则返回 `ErrInvalidAmount`；来源系数必须落在合法区间，来源种类为空返回 `ErrInvalidSource`。
11. 阵营数量、每阵营档位数、流水条数都受配置硬顶，超出分别返回 `ErrFactionLimit`、`ErrTierLimit`、`ErrLedgerFull`，不得静默淘汰旧数据。
12. 快照保留累计值、余额、已花费、当日累计、共享开关、等级档与角色分桶；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：同一账号同一阵营的增益、兑换与日切共用同一临界区，并发增益不得突破当日上限，也不得把同一份额度算两次；快照必须一次性原子读取，恢复要么全成要么全不成；所有上限都是硬顶，不能靠追加记录绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发增益与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-dev2-02`，包名 `task`，源文件 `faction_reputation_ledger.go`，测试位于 `tests/test_faction_reputation_ledger_test.go`。
