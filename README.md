# batch52-go-game-other-02

模块路径：`gsb/batch52-go-game-other-02`
包名：`task`
实现文件：`game_config_reloader.go`
类型：`GameConfigReloader`

## 题面

赛季活动配置热更新上线后，运营改完一层配置，部分玩家立刻看到新奖励，另一部分还停在旧数值，回滚一次又把两层配置混在一起。值班同学先后重启了配置服务与网关，问题依旧，最后只能把活动层整层摘掉，玩家又反馈奖励缩水。配置中心显示三层都已下发成功，但不同网关实例读到的合并结果并不相同，日志里也找不到哪一层被拒绝。落点是 gsb/batch52-go-game-other-02 的 game_config_reloader.go，类型 GameConfigReloader，当前分层、代际与回滚都没有生效。

公开入口：NewGameConfigReloader(ReloaderConfig) *GameConfigReloader；Load(LayerUpdate) (LoadResult, error)；LoadBatch([]LayerUpdate) (LoadResult, error)；Layer(string) (LayerInfo, bool)；Get(string) (string, bool)；GetAt(string, int) (string, bool)；Keys() []string；Generations() int；Rollback() error；Subscribe(string, func(string, string, int, int)) error；Validate(LayerUpdate) []string；Snapshot() ([]byte, error)；Restore([]byte) error。Layer 返回该层名称、当前版本、键数与所在代际。

下面每一条都要能在同一进程内用固定输入复现，不依赖真实文件监听或外部信号。需要落实：1) 层名只认 default、env、active，其它层名报 ErrUnknownLayer；2) 每层版本号必须严格递增，过期版本报 ErrStaleVersion 且现网值保持不变；3) 空键或纯空白键报 ErrInvalidKey，单值长度超过 MaxValueLen 报 ErrValueTooLarge；4) 以 .port 结尾的键必须是 1 到 65535 的十进制整数，否则报 ErrInvalidValue；5) 合并按 default 小于 env 小于 active 的优先级整键覆盖，列表值整体替换而不是拼接，未出现的键保留低层值；6) 成功加载才换代，代际号从 0 开始逐次加一，内容完全相同视为无变化，不换代也不通知，Load 结果的 Changed 与 Generation 要如实反映本次是否换代；层与层之间不做深合并，键名就是完整键，点号只是名字的一部分；7) 被订阅的键在换代后只通知一次，回调携带旧值、新值、旧代际与新代际，值没变的键不通知；8) 回滚只允许退一代且不能连续回滚，回滚同样产生新代际并触发订阅通知，没有上一代时报 ErrNoRollback；9) 单层键数超过 MaxKeysPerLayer 时整层拒绝；10) 某一层加载失败时，同一批里其它层的新版本也不能生效，整代切换是原子的；11) 读取方持有旧代快照时继续读到旧值，不允许出现半新半旧；12) 校验告警（不是错误）的键仍随新代生效，但结果里要保留告警列表。

硬约束：Load、LoadBatch、Get、Generations 会被多个请求协程并发调用，换代必须一次性可见；同一代内的所有读取看到同一份合并结果；换代期间旧代数据必须保持可读，订阅回调不得在持锁状态下执行，回调里再次读取配置不能死锁。快照保存各层原文、版本号与代际号，恢复后不得重新触发订阅通知，也不得重放校验副作用。单层键数与单值长度都是硬上限。

验收以 go test ./... 的 15 条用例全过为准；测试不得修改、跳过或按固定输入写死。并发换代与恢复后读取请自行验证。恢复后 Layer 的版本号、Generations 计数与 Keys 列表都要回到快照时刻。只做本地实现。

## 运行方式

在本题包目录下执行：

```bash
go build ./...
go vet ./...
go test ./... -count=1
```

测试文件位于 `tests/test_game_config_reloader_test.go`，共 15 个用例。

也可以单独运行某个用例：

```bash
go test ./tests -run TestXxx -count=1 -v
```
