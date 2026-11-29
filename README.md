# batch52-go-game-other-01

模块路径：`gsb/batch52-go-game-other-01`
包名：`task`
实现文件：`mod_manifest_validator.go`
类型：`ModManifestValidator`

## 题面

模组服务器并入社区包之后，玩家一进存档就卡在加载界面，日志里只留下一句“清单无法解析”，客服拿不到任何可复现的冲突信息。运营侧已经复现三次，只有把所有模组关掉才能进档，而关掉之后又有玩家反馈任务链和地图资源缺失。问题集中在 gsb/batch52-go-game-other-01 的 mod_manifest_validator.go，类型 ModManifestValidator 目前对清单、依赖、冲突与替换关系全部视而不见，加载集合与顺序都是空的。请把这套清单裁决补全，模块路径与文件名保持不变。

公开入口保持这些签名：NewModManifestValidator(ValidatorConfig) *ModManifestValidator；AddManifest(Manifest) error；RemoveManifest(string) error；Resolve() (*Resolution, error)；Order() ([]string, error)；Conflicts() []Conflict；EnableSet() []string；ManifestCount() int；SetEnabled(string, bool) error；Explain(string) string；Snapshot() ([]byte, error)；Restore([]byte) error；CompareVersions(string, string) int。

需要落实的故障与边界：1) 单个标识只允许一个版本，重复登记不同版本报 ErrDuplicateID，同版本重复登记幂等成功；2) 清单总数超过 MaxManifests、单个模组依赖数超过 MaxDepsPerMod 时整条拒绝，不改变已有清单，移除不存在的标识报 ErrManifestNotFound；3) 版本号必须形如三段整数并可带点分预发布后缀，非法格式报 ErrInvalidVersion，比较时逐段按整数进行，同号预发布版排在正式版之前，预发布段内纯数字段按数值、其余按字典序；4) 必选依赖缺失或版本不落在区间内报 ErrUnsatisfiedDependency，区间下界含、上界不含；5) 冲突声明双向生效，任一方声明即视为冲突，Conflicts 按标识字典序给出冲突对，Resolve 报 ErrManifestConflict，Resolve 结果里的 Enabled 与 Order 要为最终启用集合与加载顺序；6) 依赖成环时返回 *CycleError，Members 为环上全部标识并按字典序排列，自依赖同样算环；7) 同层就绪模组按标识字典序选取，Order 的结果与调用次数无关；8) 被禁用的模组连同仅依赖它的模组一起退出启用集合，Explain 要标注连带原因并带出导致禁用的依赖标识，与被禁模组无关的模组保持启用；9) 替换关系生效后被替换者退出集合，同一标识只保留一个生效版本；10) 可选依赖缺失不阻断解析，但要进入结果的未满足列表；11) 两个模组互相声明替换同一目标时按标识字典序保留一个，另一个进入压制列表；12) 被替换者自身声明的依赖仍须在最终集合中被满足，否则整体无解。

硬约束：AddManifest、RemoveManifest、SetEnabled 与 Resolve 会被装载线程并发调用，单次解析看到的清单必须是一致快照；同一清单集合重复解析得到的启用集合、顺序与版本映射逐项相同；解析过程不得修改调用方传入的清单切片与依赖切片，返回的顺序切片由调用方持有后也不再被内部改写。快照要保存启用标记与解析版本号，恢复后若清单集合或启用标记与当前解析结果不一致，必须重新解析，不能复用旧结果。上限是硬边界，超限报错而不是截断。

验收以 go test ./... 的 15 条用例全部通过为准，测试文件不得改动、不得跳过、不得按固定输入写死返回值；并发解析与恢复后重新解析请自行验证。同一份清单连续解析三次，Enabled、Order 与 Versions 三者要逐项一致；补齐缺失依赖后无需重建校验器即可重新解析成功。只做本地实现。

## 运行方式

在本题包目录下执行：

```bash
go build ./...
go vet ./...
go test ./... -count=1
```

测试文件位于 `tests/test_mod_manifest_validator_test.go`，共 15 个用例。

也可以单独运行某个用例：

```bash
go test ./tests -run TestXxx -count=1 -v
```
