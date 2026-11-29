开放世界载具关卡的动态顶点流每隔几帧就整批错位，车体轮廓被拉成锯齿，进程重启之后又出现同一段缓冲被两个绘制批次同时写入。定位到 `gsb/batch52-go-game-render-02` 的 `vertex_stream_allocator.go`：`VertexStreamAllocator` 在块尾换块、对齐取整和帧栅栏回收三处口径不一致，退役区间在栅栏之前就被重新分配，快照恢复后帧号也跟着回退。请在模块 `gsb/batch52-go-game-render-02` 的 `vertex_stream_allocator.go` 中修好 `VertexStreamAllocator`，包名 `task`，测试经 `gsb/batch52-go-game-render-02` 导入。

关键签名：

```go
NewVertexStreamAllocator(blockSize int64, blockCount int, alignment int64) (*VertexStreamAllocator, error)
Reserve(size int64) (Allocation, bool, error)
Bind(handle Allocation) (Binding, error)
CommitFrame() uint64
BeginFrame(frame uint64) error
Release(handle Allocation) error
FenceRetired(frame uint64) int
Capacity() CapacityInfo
Stats() AllocatorStats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 块大小、块数量与对齐粒度都必须为正，且块大小能被对齐整除，否则返回 `ErrInvalidConfig`，构造失败不得留下半初始化对象。
2. 分配必须确定：相同配置下重复同一串预留请求，得到的块号、偏移、大小、帧号与代数逐个相同，不依赖遍历顺序或随机数。
3. 每次预留的偏移按对齐粒度向上取整，块内从低地址优先取第一个足够大的空洞；块尾放不下时换到下一块，换块后偏移从该块起点重新对齐。
4. 单次预留不得超过块容量的四分之一，超过或请求非正数都返回 `ErrReserveTooLarge`；被拒的请求不得改变任何块的空闲布局。
5. 所有块都无法容纳时返回 `ErrOutOfCapacity`，不得静默扩容或覆盖仍在使用中的区间；`Reserve` 的第二个返回值表示当前碎片是否已建议整理。
6. `CommitFrame` 结束当前帧并返回新的帧号；`BeginFrame` 只接受不小于当前帧号的显式帧号，回退返回 `ErrFrameRegression`。
7. `Release` 把区间按当前帧号挂起，`FenceRetired` 只回收帧号严格早于所传帧的区间，同帧退役的区间必须继续可 `Bind`；回收后再次 `Bind` 返回 `ErrStaleHandle`。
8. 重复释放同一区间、绑定从未签发过的句柄、句柄块号越界分别返回 `ErrStaleHandle`、`ErrUnknownHandle`、`ErrBlockMismatch`。
9. `Capacity` 的已用字节按请求大小累加，不含对齐填充；`Stats` 分别给出累计分配数、当前挂起数、已回收数，回收后挂起数要减回去。
10. 环形游标追上尚未过栅栏的区间时必须整体等待一帧，不能跳过该区间去复用后面更大的空洞，否则同一块显存会被两帧同时写入。
11. 对齐碎片超过阈值时允许整理，但整理只能发生在帧边界，且必须使整理前发出的全部句柄失效，不得悄悄改变已有句柄的偏移。
12. 单帧预留总量超过单块容量一半时返回 `ErrFrameBudget`，而不是靠增加块数把预算摊薄。

硬约束：`Reserve`、`Release`、`FenceRetired`、`CommitFrame` 与快照读取共用同一临界区，并发分配与回收只能看到完整的一份块布局；快照必须原子读取，恢复要么整份成功要么保持原状态，已退役未过栅栏的区间要连帧号一起还原；块数、单次预留上限与单帧预算都是硬边界，不能靠重复请求绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发分配与重启后的栅栏恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-game-render-02`；包名：`task`；测试文件位于 `tests/`，经模块路径导入。
