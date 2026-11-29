# batch52-go-game-render2-03

- 模块路径：`gsb/batch52-go-game-render2-03`
- 包名：`task`
- 文件名：`foliage_scatter_planner.go`
- 类型：`FoliageScatterPlanner`

## 题面

<!-- PROMPT-START -->
新地形上线后同一片草坡在山脚看是均匀的，走到坡顶就出现明显条纹和空洞，切块接缝处的灌木一边有一边没有，改一次密度整张地图的编号全部重排。问题在模块 gsb/batch52-go-game-render2-03 的 foliage_scatter_planner.go，类型 FoliageScatterPlanner，需要把分块散布、密度采样、预算抽稀与切块重建补齐。

候选点按一米步长在分块的水平范围内铺开，每个候选点用双线性采样从密度遮罩取值，再用分块种子做一次稳定哈希决定是否保留；保留下来的实例缩放取零点五加零点五倍密度。每个分块在登记时占用一个编号段，实例标识等于段号乘一百万加位次；同一分块同一随机种子必须给出逐项一致的实例序列。实例列表与可见性结果都按标识升序输出，前者是整块散布的顺序，后者只做视锥过滤，不得重新编号。

公开接口：NewFoliageScatterPlanner() *FoliageScatterPlanner、SetChunk(id string, bounds Box) error、PaintDensity(chunkID string, mask Mask) error、PaintSlope(chunkID string, slope Mask) error、Scatter(chunkID string, seed uint64) ([]Instance, error)、Rebuild(chunkID string) error、SetBudget(chunkID string, max int) error、LodFor(chunkID string, dist float64) int、SetLodBands(bands []float64) error、SetHysteresis(h float64) error、SetSlopeLimit(max float64) error、Visible(chunkID string, frustum Frustum) ([]Instance, error)、ChunkCount() int、Snapshot() ([]byte, error)、Restore([]byte) error。

要修的故障：
一、分块标识为空或包围盒颠倒仍被登记。
二、标识重复时后一条覆盖前一条，前一块的实例全部丢失。
三、密度遮罩尺寸与数值个数不符时按最小值补齐，采样越界。
四、没有画过密度遮罩的分块照样散布出满屏实例。
五、密度为零的分块返回错误而不是空列表。
六、同一分块连续两次散布结果不同，因为种子没有固定。
七、换种子后实例序列完全不变，抽稀只按位次。
八、预算只截断尾部，保留下来的实例全部集中在分块一角。
九、距离分档没有配置，任何距离都返回同一档。
十、相机在小范围内来回移动时档位反复跳变。
十一、可见性查询把分块外的实例也算进去，输出顺序随映射遍历变化。
十二、重建一块时把相邻分块的实例一起重算，已编辑内容被冲掉。

硬约束：密度为零的分块仍参与实例编号占位，后续增删不会改变其他分块的序号；坡度超过配置上限的位置即使密度遮罩为满也不生成实例；抽稀阈值恰好等于实例哈希值时保留该实例，不因浮点比较误差丢弃。重建只影响被编辑的分块，其余分块的实例序列逐项不变；快照要能跨进程恢复分块、遮罩与实例，恢复后重新散布结果与恢复前一致；预算与分块数都是硬上限。

验收：go test ./... 的 15 条用例全过，测试不许改、不许跳过、不许按固定输入写死；重建与恢复自行验证；只做本地实现。
<!-- PROMPT-END -->

## 运行

```bash
go test ./... -count=1
```
