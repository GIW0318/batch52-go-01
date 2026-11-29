室内镜面地板每隔几帧闪一次黑块，回放显示同一探针的六个面在同一帧被反复排队，卷积步数和捕获面各自记账，预算实际翻了一倍；探针被删除后，它的捕获任务还在队列里，槽位却被下一帧的新探针抢走。请在模块 `gsb/batch52-go-game-render-04` 的 `reflection_probe_scheduler.go` 中修好 `ReflectionProbeScheduler`，包名 `task`，测试经 `gsb/batch52-go-game-render-04` 导入。

关键签名：

```go
NewReflectionProbeScheduler(maxProbes, facesPerFrame, maxConvolveSteps, maxUploadBytes int) (*ReflectionProbeScheduler, error)
AddProbe(desc ProbeDesc) error
RemoveProbe(id string) (int, error)
MarkDirty(id string, faces []Face) error
Schedule(camera Vec3, frame uint64) ([]CaptureTask, error)
FacesFor(id string) []Face
ConvolveSteps(id string) int
CommitFace(id string, face Face) (uint64, error)
Ready(id string) bool
AssignSlot(id string, slot int) error
ReleaseSlot(slot int) error
Stats() ProbeStats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 探针上限、每帧捕获面数、每帧卷积步数与每帧上传字节都必须为正，否则返回 `ErrInvalidConfig`；配置在构造后不可放大。
2. 探针标识去空白后必须非空，半径必须为正，分辨率必须是 2 的幂且落在支持区间，否则返回 `ErrInvalidProbe`；重复标识返回 `ErrProbeExists`，超出探针上限返回 `ErrTooManyProbes`。
3. `MarkDirty` 对同一探针同一面多次标记只保留一份，面号越界返回 `ErrInvalidFace`，未知探针返回 `ErrUnknownProbe`；被拒的标记不得改动已有脏面集合。
4. 排期优先级按影响半径减去相机距离计算，分数高的先排；分数相同时按探针登记序号升序稳定排序，不得依赖 map 遍历。
5. 每帧捕获面数受 `facesPerFrame` 硬顶约束，同一探针同一面在一帧内只入队一次；每面上传字节按分辨率平方乘四计算，累计不得超过 `maxUploadBytes`。
6. `FacesFor` 返回当前帧该探针已排定的面号并按升序排列；`ConvolveSteps` 返回该探针本帧获得的 mip 步数，步数按 `log2(分辨率)` 计算，并与捕获面共用本帧预算。
7. `CommitFace` 只接受本帧已排定的面，完成后把该探针的捕获版本加一并返回新版本；六个面都提交过且 mip 链完整之前 `Ready` 必须为假。
8. `AssignSlot` 把探针绑定到图集槽位，同一探针对同一槽位重复绑定视为成功；`ReleaseSlot` 只把槽位挂起，至少跨两帧且引用它的绘制指令退役后才真正回收。
9. `Schedule` 拒绝小于当前帧号的帧号并返回 `ErrFrameRegression`；快照保留捕获版本、脏面集合与槽位映射，恢复后版本号必须从快照的最大值继续单调递增。
10. 探针被移除后，它已经排队的捕获任务全部作废，但已经上传的面要保留到槽位回收完成，不得在移除当帧把槽位内容清空。
11. 预算不足时允许只捕获部分面，未捕获的面继续沿用上一版本，采样侧必须能凭版本戳识别新旧，不能把半套新面当成完整立方体贴图。
12. 两个探针争用同一槽位时后到者必须被拒并返回 `ErrSlotBusy`，不得覆盖先到者的内容，也不得把先到者的映射改到别的槽位。

硬约束：`MarkDirty`、`Schedule`、`CommitFace`、`AssignSlot` 与快照读取共用同一临界区，并发排期与提交只能看到完整的探针版本状态；快照必须原子读取，恢复要么整份成功要么保持原状态；探针数、每帧面数、卷积步数与上传字节都是硬上限，不能靠重复入队绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交与探针移除后的槽位回收请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-game-render-04`；包名：`task`；测试文件位于 `tests/`，经模块路径导入。
