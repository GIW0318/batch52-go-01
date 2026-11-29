# batch52-go-game-render2-01

- 模块路径：`gsb/batch52-go-game-render2-01`
- 包名：`task`
- 文件名：`portal_visibility_graph.go`
- 类型：`PortalVisibilityGraph`

## 题面

<!-- PROMPT-START -->
地下城关卡改成按房间流式加载后，玩家穿过走廊时右侧墙体整片消失，退回去又出现；同一间房在两台机器上算出的可见单元数对不上，最远的侧厅有时算进去有时不算。问题落在模块 gsb/batch52-go-game-render2-01 的 portal_visibility_graph.go，类型 PortalVisibilityGraph，需要把可见性图的登记、查询、增量重算与恢复补齐。

它把场景房间登记为单元，把房间之间的开口登记为传送门。相机视口先归一化成单位矩形，每个传送门在归一化视口平面上给出一个开口矩形；子单元能看到的范围等于父单元裁剪矩形与开口矩形的交集，交集为空就停。结果按进入深度升序、深度相同按单元标识升序输出，同一帧重复查询必须逐项一致。

公开接口：NewPortalVisibilityGraph() *PortalVisibilityGraph、AddCell(id string, bounds Box) error、AddPortal(id, from, to string, quad Quad) error、SetPortalState(id string, open bool) error、SetPortalAjar(id string, openness float64) error、SetOpenThreshold(t float64) error、SetMaxDepth(n int) error、SetMaxCells(n int) error、Query(cam Camera, budget Budget) (Visible, error)、MarkDirty(cellID string) error、Rebuild() error、Path(from, to string) ([]string, error)、Snapshot() ([]byte, error)、Restore([]byte) error。

要修的故障：
一、相机落在所有单元之外时不报错，返回空集合冒充成功。
二、单元标识为空或包围盒上下界颠倒仍被登记，标识重复时后一条静默覆盖前一条。
三、传送门两端指向未登记单元照样入图。
四、门已关闭仍被当作可通行通道。
五、门框与父裁剪矩形交集为空，子单元还是被算进可见集合。
六、深度上限只管入队不管出队，超限单元仍然出现在结果里。
七、单元数上限被忽略，结果集无限膨胀。
八、结果按映射遍历顺序输出，同一帧两次查询顺序不同。
九、脏标记只作用于自身，相邻单元的邻接关系没有跟着失效。
十、重建把未脏单元的修订号一起推进，下游缓存全部作废。
十一、Path 返回最长门链，遇到已关闭的门也不绕开。
十二、快照恢复后门的开合状态与单元边界丢失。

边界与硬约束：相机恰好落在单元边界上时，按包含该点的最小单元归属，不重复计入两个单元；门半开时按配置的通行阈值判定，低于阈值视为关闭，不参与裁剪；同一单元只记录首次到达的深度与裁剪矩形，已被深度上限截断的单元不因另一条更短路径的到达而复活。

并发查询只读同一份已构建的邻接表，重建期间在途查询继续使用旧表并返回完整结果，不允许半新半旧；快照跨进程恢复后，重建出的结果要与恢复前逐项一致；单元数、深度、门数都受硬上限约束，超限返回错误而不是截断。

验收：go test ./... 的 15 条用例全过，测试不许改、不许跳过、不许按固定输入写死；并发查询与重建、快照恢复自行验证；只做本地实现，不提交上游。
<!-- PROMPT-END -->

## 运行

```bash
go test ./... -count=1
```
