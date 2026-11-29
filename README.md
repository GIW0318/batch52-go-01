新赛道版本上线后，道路在分块边界出现错位台阶，弯道内侧的纹理被拉伸，闭合环路的接缝处两侧法线对不上。回放显示相邻分块的边界采样用了块内距离，横坡过渡也在每块重新起算，长直道的分块数量还随容差忽多忽少。请在模块 `gsb/batch52-go-game-render-05` 的 `road_spline_mesher.go` 中修好 `RoadSplineMesher`，包名 `task`，测试经 `gsb/batch52-go-game-render-05` 导入。

关键签名：

```go
NewRoadSplineMesher(maxControlPoints, maxChunkVertices int, maxChunkLength float64) (*RoadSplineMesher, error)
AddSpline(desc SplineDesc) error
RemoveSpline(id string) (int, error)
UpdateSpline(id string, points []Vec3) (int, error)
BakeRange(id string, startDist, endDist float64) ([]Chunk, error)
Rebake(id string) (int, error)
SetProfile(id string, profile RoadProfile) error
Length(id string) (float64, error)
SampleAt(id string, dist float64) (Sample, error)
SeamOf(id string, chunkIndex int) (Seam, error)
ChunkStats(id string) []ChunkStat
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 控制点上限、单块顶点上限与最大分块长度都必须为正，否则返回 `ErrInvalidConfig`；配置在构造后不可放大。
2. 样条标识去空白后必须非空，开放样条至少两个控制点，闭合样条至少三个，容差与路宽必须为正，否则返回 `ErrInvalidSpline`；控制点数超限返回 `ErrControlPointLimit`，重复标识返回 `ErrSplineExists`。
3. 采样必须确定：同一组控制点、同一容差与同一区间得到完全相同的采样点序列和顶点顺序；自适应步长按弦长与曲率收缩，不得依赖随机数或 map 遍历。
4. `Length` 返回样条弧长，`SampleAt` 只接受闭区间内的距离，越界返回 `ErrInvalidRange`；返回的采样要带上距离、左右边线、法线与纹理横坐标。
5. `BakeRange` 按最大分块长度切分区间，块与块首尾相接且不重叠；起点为闭区间左端，末块终点为右端，块序号从零连续递增。
6. 单块顶点数不得超过构造时的上限；容差调小导致顶点超限时按块拆分，不得丢弃采样点，也不得把超出部分截断。
7. 横坡与超高按全局弧长线性过渡：过渡段内取值随距离连续增大，超过过渡长度后保持恒定；跨块取值仍用全局距离，不得按块内距离重新起算。
8. 纹理横坐标按弧长推进，每十米推进一个单位；闭合样条的起点与终点共享同一截面，起点合并处的法线取两侧平均，单块烘焙算不出来时必须等相邻块就绪后补齐。
9. 相邻分块在共享边界上的左右边线顶点与法线必须一致，`SeamOf` 返回该边界的截面并标记是否与邻块匹配，块序号越界返回 `ErrInvalidRange`。
10. `UpdateSpline` 只把受控制点变化影响的块标记为脏并返回脏块数，`SetProfile` 把该样条已烘焙的块全部标记为脏；`Rebake` 只重烘脏块并返回重烘数量，未受影响的块不得重复烘焙，每烘焙一次对应块的 `Bakes` 计数加一。
11. 快照保存每条样条的采样参数、每条块的区间与边界截面；恢复时校验相邻块的接缝，校验失败返回 `ErrSeamMismatch` 而不是静默重烘，载荷损坏返回 `ErrBadSnapshot`。
12. 两条样条在平面交叉处不做自动融合，交叉块各自保留自己的左右边线与截面，不得把对向道路的边线缝进本块。

硬约束：`AddSpline`、`UpdateSpline`、`BakeRange`、`Rebake` 与快照读取共用同一临界区，并发烘焙与统计只能看到完整的一份块表；快照必须原子读取，恢复要么整份成功要么保持原状态；控制点数、单块顶点数与分块长度都是硬上限，不能靠重复请求绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发烘焙与接缝校验失败请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-game-render-05`；包名：`task`；测试文件位于 `tests/`，经模块路径导入。
