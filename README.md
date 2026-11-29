材质热更之后角色皮肤偶发纯黑，抓帧发现采样指令仍然拿着上一版的纹理描述符，而那个槽位已经被新贴图占用；把释放改成延迟回收后，偶发变成必现，因为同一个句柄在释放当帧就被解析成了零值槽位。请在模块 `gsb/batch52-go-game-render-03` 的 `descriptor_heap_allocator.go` 中修好 `DescriptorHeapAllocator`，包名 `task`，测试经 `gsb/batch52-go-game-render-03` 导入。

关键签名：

```go
NewDescriptorHeapAllocator(pageCount, slotsPerPage int) (*DescriptorHeapAllocator, error)
Alloc(kind DescriptorType) (Handle, error)
Free(handle Handle) error
Resolve(handle Handle) (Descriptor, error)
AllocTable(kind DescriptorType, count int) (TableHandle, error)
FreeTable(table TableHandle) error
BeginFrame(frame uint64) error
Migrate() (int, error)
Stats() HeapStats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 页数与每页槽位数都必须为正，否则返回 `ErrInvalidConfig`；堆总槽位是页数乘每页槽位，构造后不可扩容。
2. `Alloc` 从低地址找第一个空闲槽位并返回带世代号的句柄，`Resolve` 还原出页号、页内槽位、资源类型和世代号；同一句柄重复解析得到同一结果。
3. 句柄解析必须校验世代号：槽位被回收并重新分配后，旧世代句柄返回 `ErrStaleHandle`，不得落到新占用者身上；回收后的句柄号优先复用，便于世代号单调比较。
4. 堆内没有空闲槽位时返回 `ErrOutOfSlots`，不得覆盖仍在使用的槽位，也不得静默扩页。
5. `AllocTable` 的槽位数必须在 1 到总槽位数之间，越界返回 `ErrTableTooLarge`；表要么在单页内连续，要么占满连续整页，跨页表必须从页边界起始。
6. `Free` 只把槽位按当前帧号挂起，至少跨两帧才真正回收；同帧重复释放同一句柄只计一次，不得把挂起数累加两次。
7. `FreeTable` 按表的槽位数挂起，回收前 `LiveTables` 保持不变；两帧之后占用、挂起与表计数一起归零。
8. `BeginFrame` 只接受不小于当前帧号的帧号，回退返回 `ErrFrameRegression`；帧号推进是回收挂起槽位的唯一触发点。
9. 快照覆盖每页占用位图、句柄表、世代计数与挂起队列；恢复后新分配的世代号必须严格大于快照里的最大值，历史句柄不得复活。
10. 释放之后立刻对同一句柄调用 `Resolve` 必须返回 `ErrStaleHandle`，而不是返回零值槽位或 `Descriptor{}` 加空错误。
11. 跨页表请求在没有连续整页可用时直接返回 `ErrNoContiguousPages`，不得拆成两段分别落在不同页上凑数。
12. `Migrate` 把存活描述符按原相对顺序压到最低地址的连续槽位，外部句柄映射保持不变；目标页不足导致搬迁失败时返回 `ErrMigrationFailed`，原页必须继续可用，已重写的句柄表要整体回滚。

硬约束：`Alloc`、`Free`、`AllocTable`、`BeginFrame`、`Migrate` 与快照读取共用同一临界区，并发分配和回收只能看到完整的一份页占用状态；快照必须原子读取，恢复要么整份成功要么保持原状态；页数、每页槽位与表长度都是硬上限，不能靠重复申请绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发回收与搬迁失败回滚请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-game-render-03`；包名：`task`；测试文件位于 `tests/`，经模块路径导入。
