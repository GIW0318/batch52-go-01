# batch52-go-game-other2-03

## 题面

德州赛事结束后运营与客服同时收到申诉：一名玩家全下筹码只够一半盲注，系统却按满额记了他的投入；两人牌力完全相同时底池分不干净，多出的一枚筹码凭空消失；还有人弃牌后仍被算进边池争夺名单，赢了不该赢的那一层。复核时更发现服务重启后每个座位的投入和弃牌标记全部归零，重新结算出的净额之和不为零。请在模块 `gsb/batch52-go-game-other2-03` 的 `poker_pot_settler.go` 中补全 `PokerPotSettler`，包名 `task`，测试经 `gsb/batch52-go-game-other2-03` 导入。

关键签名：

```go
NewPokerPotSettler(maxSeats int) *PokerPotSettler
Post(seat int, amount int64, kind string) error
AllIn(seat int, amount int64) error
Fold(seat int) error
Showdown(hands map[int]Hand) (Settlement, error)
SidePots() ([]Pot, error)
Refund(seat int) (int64, error)
SetBlinds(sb, bb int64) error
Audit() (Ledger, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
CompareHands(a, b Hand) (int, error)
```

行为要求：

1. 座位号只接受零到 `MaxSeats` 减一，配置桌位数更小时以配置为准，越界返回 `ErrInvalidSeat`；单次投入只接受一至 `MaxAmount`，越界返回 `ErrAmountRange`；投入类型只认 `ante`、`sb`、`bb`、`call`、`raise`，其他取值返回 `ErrInvalidKind`。
2. `SetBlinds` 要求小盲大于零且大盲恰好是小盲两倍，否则返回 `ErrInvalidBlinds`；只记录盲注，不替座位补投入；结算之后再调用返回 `ErrAlreadySettled`。
3. `Post` 按座位累加投入并计入总池；已弃牌座位再投入返回 `ErrAlreadyFolded`，已结算后再投入返回 `ErrAlreadySettled`，被拒绝的投入不得改变任何计数。
4. `AllIn` 标记该座位全下并把本次金额计入投入；全下金额不足以补齐盲注时只按实际金额入池，缺口不向其他座位追缴，也不生成欠款。
5. `Fold` 标记座位弃牌，重复弃牌返回 `ErrAlreadyFolded`；弃牌玩家已经投入的筹码留在底池里，但不进入任何一层的争夺名单。
6. `SidePots` 按投入档位从低到高切层，每层金额等于所有座位在该层新增投入之和，`Pot.Layer` 记该层上限投入，争夺名单只含未弃牌且投入不少于该层的座位并按座位号升序；某层没有争夺者时并入下一层，弃牌玩家的投入仍计在金额里。
7. `Showdown` 要求每个未弃牌座位都提供恰好五张合法牌，牌面二到十四、花色零到三；缺牌返回 `ErrMissingHand`，张数或牌面非法返回 `ErrInvalidHand`；结算成功后再次调用返回 `ErrAlreadySettled`。
8. `CompareHands` 依次比较牌型：高牌、一对、两对、三条、顺子、同花、葫芦、四条、同花顺；牌型相同逐项比较关键点数与踢脚，A2345 按五点顺处理，完全相同时返回零。
9. 每层底池由最佳牌型的赢家平分，除不尽时按座位号从小到大每位赢家多发一枚筹码，发完即止；所有层发完后赢家所得之和必须等于该层金额。
10. 结算结果中的 `Payouts` 覆盖每个参与座位，未赢者记零；`Net` 等于所得减投入，所有参与座位的净额之和必须为零。
11. `Refund` 在摊牌前退回无人跟注的超额部分，金额等于该座位投入减去其他座位的最高投入，同时从该座位投入与总池中减去退回额，第二次调用返回零；已弃牌返回 `ErrAlreadyFolded`，已结算返回 `ErrAlreadySettled`。
12. `Audit` 汇总每座位投入、弃牌与全下名单、实际参与座位数、总投入和盲注设置；`Snapshot` 原子覆盖这些状态，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不破坏当前牌桌。

硬约束：桌位数、单次投入、底池层数与总投入都有硬上限；投入、全下、弃牌、退款与摊牌共用同一临界区；摊牌只能成功一次，快照要么全成要么全不成；并发投入不得丢筹码，净额守恒是最终验收条件。

验收：在包目录执行 `go test ./...`，全部 15 条用例必须通过；不得改动用例、跳过或按固定牌面写死结果；并发投入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-other2-03`，包名 `task`，实现文件 `poker_pot_settler.go`。
