幻化衣柜跨版本迁移后，外观收藏页和角色装备栏对不上：有玩家先打副本掉落了某件头盔，后来又用商城币买了一次，收藏页显示成商城来源，成就统计里这条外观被算了两次；有玩家把披风槽隐藏起来搭配套装，切换另一套幻化之后隐藏状态被清空，取消隐藏也找不回原来的披风；还有运营导入旧版外观记录时，一条无法映射的旧编号让整批两千条数据回滚，玩家一个外观都没收到。请在模块 `gsb/batch52-go-game-dev2-05` 的 `transmog_wardrobe.go` 中修好 `TransmogWardrobe`，包名 `task`，测试经 `gsb/batch52-go-game-dev2-05` 导入。

关键签名：

```go
NewTransmogWardrobe(cfg WardrobeConfig) *TransmogWardrobe
SetNow(now time.Time)
RegisterAppearance(spec AppearanceSpec) error
BindChar(accountID, charID, class string, level int, weaponType string) error
Unlock(accountID, appearanceID, source string) error
Unlocked(accountID string) ([]Appearance, error)
SaveOutfit(accountID, name string, slots []SlotChoice) (Outfit, error)
Apply(charID, outfitID string) (Applied, error)
Clear(charID string) error
HideSlot(charID, slot string, hidden bool) error
Validate(charID string, outfit Outfit) ([]Issue, error)
ImportLegacy(accountID string, records []LegacyRecord) (int, error)
Current(charID string) (Applied, error)
Rollback(charID string) (Applied, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 外观元数据先登记后使用，槽位只认头、肩、胸、手、腿、脚、武器、副手八类，等级门槛不得为负，重复登记同一编号返回 `ErrDuplicateAppearance`。
2. 角色必须绑定到账号并带上职业、等级与武器类型；同一角色不能改绑到另一个账号，账号或角色为空分别返回 `ErrInvalidAccount`、`ErrInvalidChar`。
3. 解锁来源只认成就、掉落与商城三种，其他取值返回 `ErrInvalidSource`；外观未登记返回 `ErrUnknownAppearance`，单账号解锁总数受配置硬顶，超出返回 `ErrAppearanceLimit`。
4. 同一外观被多个来源重复解锁时只保留最早一条记录，后到的商城解锁只作为审计信息，不改变来源与解锁时刻。
5. `SaveOutfit` 要求名称非空、槽位列表非空、槽位不重复且不超过配置上限，任一外观未解锁返回 `ErrNotUnlocked`；账号保存的套装数受硬顶，超出返回 `ErrOutfitLimit`。
6. `Validate` 逐槽检查外观是否存在、是否已解锁、职业、等级与武器类型，返回按槽位名升序排列的问题列表，问题码只使用约定的六个常量。
7. `Apply` 要求角色已绑定、套装属于同一账号，归属不符直接返回 `ErrCrossAccount` 且不再逐槽校验；任一槽位不合法就整单拒绝并返回 `ErrInvalidOutfit`，不得出现部分槽位生效。
8. 套用成功要记录上一套槽位与上一套编号以便回滚；`Rollback` 恢复上一套，`Clear` 清空当前套用，没有可回滚内容或没有套用时分别返回 `ErrNoRollback`、`ErrNotApplied`。
9. 隐藏某个槽位后，该槽的幻化选择仍然保留但不再显示，取消隐藏时恢复原选择；隐藏状态与整单套用互斥，重新套用要清除旧隐藏标记。
10. 套装外观在同一套装部件齐全时提供整体替换，缺件时按普通外观逐槽处理；不属于同一套装的外观不得混入套装替换。
11. 导入旧版记录时，无法映射的编号与非法来源跳过并计入返回的跳过数，不阻断整批；单批条数超过配置上限返回 `ErrImportLimit`。
12. 同一角色并发套用只允许最后一次生效，读到的一定是某一套完整槽位而不是两次写入的混合；快照覆盖外观元数据、账号解锁、套装、角色绑定、当前套用与隐藏状态，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot`。

硬约束：套用、清空、回滚与隐藏共用同一临界区，同一角色并发套用不得产生混合状态；快照必须一次性原子读取，恢复要么全成要么全不成；外观数、套装数与导入批次都是硬顶，不能靠追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发套用与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-dev2-05`，包名 `task`，源文件 `transmog_wardrobe.go`，测试位于 `tests/test_transmog_wardrobe_test.go`。
