# batch52-go-safety-sys-01

- 模块路径：`gsb/batch52-go-safety-sys-01`
- 包名：`task`
- 源文件：`overlay_copyup_guard.go`

## 题面

容器镜像分层升级后，运维在宿主机上看到两件怪事：基础层里一个带设置位的诊断工具在可写层被改写后仍然保留提权能力，另一个早已删除的配置文件在下层目录重新挂载后又冒了出来。定位到 gsb/batch52-go-safety-sys-01 的 overlay_copyup_guard.go，请修好 OverlayCopyUpGuard，公开签名保持不变：NewOverlayCopyUpGuard(GuardConfig) *OverlayCopyUpGuard、AddLayer(Layer) error、AddEntry(string, Entry) error、DetachLayer(string) error、Resolve(string) (Layer, error)、Plan(string, Op) (CopyPlan, error)、Allow(string, Op) error、CopyUp(string) (Result, error)、Whiteout(string, string) error、Opaque(string) error、Visible(string, View) (bool, error)、EntryAt(string, View) (Entry, bool, error)、Verify(string) (Report, error)、Sweep() int、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 只读层上的写操作必须先复制到可写层，复制计划要标出是否需要复制、来源层与目标层；只读打开不得触发复制。
2. 可写层已有同名条目时不再复制，重复复制按未复制返回，内容保持唯一一份。
3. 带设置位的可执行文件复制后内容不变，但设置位与文件能力必须按上层文件系统能力剥离，属主按配置的属主映射重写，不能让旧属主的权限跟过来。
4. 下层同一 inode 的硬链接份数超过允许值时，复制必须整体断开链接，每一份留独立副本，并在结果里记录断开后的份数。
5. 白障只能遮蔽下层的同名条目，白障本身也不是可见文件；对任何下层都不存在的路径建白障要报错；重复建白障幂等。
6. 不透明目录只遮蔽本层以下的内容，同一层里已经存在的兄弟条目仍然可见，不能被一并吞掉。
7. 路径解析按层自顶向下短路，命中白障立即停止下探并返回白障错误，不得继续落到更深的层。
8. 路径长度超过上限、层数超过上限的请求整条拒绝，不允许截断路径或忽略多余层。
9. 可写层累计字节超过上限时拒绝复制，失败后不得留下半份条目；已复制的条目重复复制不重复计费。
10. Sweep 清掉指向已摘除层的失效白障并返回条数；Verify 汇总层数、可写层字节、白障与不透明目录的一致性问题。
11. 快照要带上可写层条目、白障与不透明目录；恢复后可见性、复制状态与中断前一致。

硬约束：CopyUp 会被多路请求并发调用，同一路径只允许真正复制一次，其余请求看到完整结果而不是半份；快照与复制并发时不得拍到写了一半的条目；可写层容量是硬顶，超限只能拒绝，不能先写后清。重启恢复只依赖快照，不允许靠重放调用日志补齐。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发复制与重启恢复自己构造场景验证；只做本地实现，不改动其它包。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
