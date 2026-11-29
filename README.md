# batch52-go-game-other2-02

## 题面

线上日麻赛结算组收到三类申诉：同一手牌两种拆法番数变少且无法复现；三张宝牌只加一番；两家同时荣和时点棒重复扣、庄闲支付错位，供托与立直棒没有入账。重启后振听标记和手牌一起消失，重连又能荣和刚打过的牌。请在模块 `gsb/batch52-go-game-other2-02` 的 `mahjong_hand_scorer.go` 中补全 `MahjongHandScorer`，包名 `task`，测试经 `gsb/batch52-go-game-other2-02` 导入。

关键签名：

```go
NewMahjongHandScorer() *MahjongHandScorer
SetRule(rule Rule) error
Draw(tile Tile) error
Discard(tile Tile) error
Tenpai() ([]Tile, error)
Win(ctx WinContext) (Result, error)
Score(result Result) (Payment, error)
Furiten() bool
Explain(result Result) ([]Yaku, error)
Reset() error
Snapshot() ([]byte, error)
Restore(data []byte) error
Settle(wins []WinSeat, riichiSticks, honba int) ([]Payment, error)
```

行为要求：

1. 规则只接受四人麻将，最低番数一到十三，否则返回 `ErrInvalidRule`；牌只认 `m`、`p`、`s` 与 `z`，数牌一到九、字牌一到七，越界返回 `ErrInvalidTile`；暗手最多十四张，超出返回 `ErrHandFull`。
2. `Discard` 只能打出手里确实存在的牌，否则返回 `ErrTileNotHeld` 且手牌不变；出牌若是当前听牌张，振听立即置位；振听只在自己打出的牌被鸣牌后解除，他人鸣牌不解除。
3. `Tenpai` 按暗手十三张判断，返回所有能组成四面子一雀头或七对子的进张，按万、筒、索、字及点数升序去重；暗手不是十三张时返回 `ErrHandSize`。
4. `Win` 校验暗手加进张加副露恰好十四张、每种牌不超过四张、副露形态合法；拆解覆盖顺子、刻子、杠子、对子与七对子，多种拆解时按番、符、役种数取最高，番符相同时取役种更多的一种；三暗刻在三个及以上暗刻时成立，`Dealer` 在场风等于自风时为真。
5. 役种固定为立直、门清自摸、断幺九、一杯口各一番，役牌每组一番，对对和、七对子、三暗刻各两番，混一色门清三番副露两番，清一色门清六番副露五番；前两者要求门清，花色役只取最高一项；役牌含三元牌、自风与场风；宝牌每张加一番但不构成起和役，起和判定不看宝牌。
6. 符数：七对子固定二十五符；其余二十底符，门清荣和加十符，自摸加二符，每个刻子加二符、每个杠子加八符，役牌雀头加二符，单骑、嵌张、边张听加二符，向上取整到十位。
7. 和牌番数低于规则最低番返回 `ErrNoYaku`；振听状态下荣和返回 `ErrFuriten`，自摸不受振听限制。
8. `Score` 按番符算点：底分为符乘二的番加二次方，五番、六到七番、八到十番、十一到十二番、十三番以上分别封顶两千、三千、四千、六千、八千；闲家荣和付四倍，庄家荣和付六倍，闲家自摸庄家付两倍、其余两家各付一倍，庄家自摸三家各付两倍，取整到百位；荣和的点炮支付记在 `RonPay`，自摸时 `DealerPay` 与 `EachPay` 记单家支付，`Total` 为总收点。
9. `Settle` 按座次升序结算多家和牌；每本场荣和加三百点、自摸每家加一百点；立直棒只发给座次最小的赢家，每根一千点，返回顺序与座次一致，`Payment` 带回 `Seat`。
10. 宝牌指示牌按牌面推下一张，数牌九回一、字牌七回一；同一指示牌重复出现时每张各自生效，不因同牌去重。
11. `Furiten` 给出当前振听标记；`Explain` 返回与结果一致的役种明细，不重新计算点数；`Reset` 清空手牌、副露与振听，但保留规则。
12. `Snapshot` 保留规则、暗手、副露、振听标记与最近出牌；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot`，恢复后仍能判断听牌。

硬约束：手牌、副露与宝牌数有硬上限；拆解与结算同临界区；快照全成或全不成；重复结算座次与点数一致。

验收：在包目录执行 `go test ./...`，全部 15 条用例必须通过；不得改动用例、跳过或按固定牌型写死结果；并发结算与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-other2-02`，包名 `task`，实现文件 `mahjong_hand_scorer.go`。
