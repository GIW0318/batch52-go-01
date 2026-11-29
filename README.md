# batch52-go-game-other2-04

## 题面

数独专栏改版后，运营收到三批反馈：同一期题目在手机上能搜出两个解，第二解和标准答案只差一个宫；同一个种子重跑，编辑部和测试环境拿到不同题面；困难题在低配设备上生成时卡住半分钟，最后弹出的还是错误答案而不是提示。还有一次服务重启后对称设置回到默认，已经排好的题面全部变样。请在模块 `gsb/batch52-go-game-other2-04` 的 `puzzle_grid_generator.go` 中补全 `PuzzleGridGenerator`，包名 `task`，测试经 `gsb/batch52-go-game-other2-04` 导入。

关键签名：

```go
NewPuzzleGridGenerator() *PuzzleGridGenerator
Generate(seed uint64, level Level) (Puzzle, error)
Solve(p Puzzle) (Grid, error)
CountSolutions(p Puzzle, limit int) (int, error)
Rate(p Puzzle) (Level, error)
Validate(p Puzzle) ([]Issue, error)
Hint(p Puzzle) (Hint, error)
SetSymmetry(mode string) error
Clone(p Puzzle) (Puzzle, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `SetSymmetry` 只接受 `none`、`rot180` 与 `mirror`，默认 `rot180`，其他取值返回 `ErrBadSymmetry`；设置只影响后续生成，不改变已经产出的题面。
2. `Generate` 只接受四档难度，未知难度返回 `ErrInvalidLevel`；同一 seed、同一难度、同一对称模式必须产出逐格相同的题面与解，结果里的 seed、难度与对称模式要原样带回；四档的目标给定数分别为四十四、三十四、二十八、二十四。
3. 生成时先造完整终盘再挖空；`rot180` 一次挖去中心对称的两格，中心格单独处理，`mirror` 按左右镜像成对处理；每挖一次都要确认解数仍不超过一，超过时立即回填该格并继续下一格，不整题重来。
4. 同一 seed 在不同难度下终盘相同但挖空序列不同，两份题面不要求互相包含；难度只由挖空结果决定，不得因为重新求解而改变已生成的格。
5. `Rate` 按给定数分档：四十及以上为入门，三十二到三十九为中等，二十六到三十一为困难，二十五及以下为专家；题面违反数独约束时返回 `ErrInvalidPuzzle`，生成结果自带的难度必须与 `Rate` 一致。
6. `Solve` 先校验越界与行、列、宫冲突，冲突返回 `ErrInvalidPuzzle`；无解返回 `ErrNoSolution`；求解使用位掩码候选，搜索节点达到 `MaxSearchNodes` 时返回 `ErrSearchLimit`，不得返回错误解；节点超限的题不计入难度评级。
7. `CountSolutions` 的 limit 必须大于零，否则返回 `ErrBadLimit`；统计到 limit 立即停止并返回该值；非法题面返回 `ErrInvalidPuzzle`，空题面在 limit 为三时返回三。
8. `Validate` 覆盖取值越界、行重复、列重复与宫重复；同一格的同一类问题只报一次，按行优先扫描，冲突记在后出现的格上，结果按行、列升序排列，空格不参与冲突判断。
9. `Hint` 只对合法且解唯一的题面工作，返回编号最小的空格及其在解中的取值；题面已满或解不唯一时返回错误，不得给出猜测值。
10. `Clone` 返回结构完全独立的新题面，修改副本的格、难度、seed 或对称模式都不得影响原题面。
11. `Snapshot` 保留对称模式与最近一次生成状态，`Restore` 整份替换；载荷损坏返回 `ErrBadSnapshot`，恢复失败不得破坏当前可用的生成器。
12. `Generate`、`Solve`、`CountSolutions`、`Hint` 与 `Snapshot` 共用同一临界区；单题生成要在两千毫秒内返回，候选遍历不得依赖 map 顺序，并发调用不得互相污染随机源。

硬约束：题面固定八十一格，搜索节点数、生成时长与解数上限都是硬边界；同一 seed 的产物必须可重复；快照要么全成要么全不成，重启后按快照继续生成要得到同一题面；并发读取不得看到半更新状态。

验收：在包目录执行 `go test ./...`，全部 15 条用例必须通过；不得改动用例、跳过或按固定题面写死结果；并发生成与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-other2-04`，包名 `task`，实现文件 `puzzle_grid_generator.go`。
