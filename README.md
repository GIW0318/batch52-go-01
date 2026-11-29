# 检查点恢复编排

凌晨的容灾演练里，一批在线服务从检查点恢复到备用宿主机后连出三类事故：有的进程挂载点仍指向源机上早已下线的数据盘，容器里看到的目录是空的；有一个服务恢复到最后一步失败，目标机的命名空间里留下半套进程，值班同学只能整机重启；还有一台目标机本来就跑着监控代理，恢复后代理被同号进程顶掉，日志直接断流。请在模块 `gsb/batch52-go-sys-virt2-01` 的 `checkpoint_restore_coordinator.go` 中补全 `CheckpointRestoreCoordinator`，包名 `task`，测试通过 `gsb/batch52-go-sys-virt2-01` 导入。

关键签名：

```go
NewCheckpointRestoreCoordinator(cfg Config) *CheckpointRestoreCoordinator
SetNow(t int64)
AddTree(t Tree) error
Checkpoint(tree string, opts Options) (Image, error)
Inspect(image string) (Manifest, error)
BindMount(image, guestPath, hostPath string) error
Verify(image string) error
Prune(keep int) error
RestoreProcess(image string, target Target) (Session, error)
Rollback(session string) error
Commit(session string) error
Sessions() []Session
Images() []Image
ExportState() ([]byte, error)
ImportState(data []byte) error
```

行为要求：

1. 进程树必须先登记；未登记的树返回 `ErrTreeNotFound`，标签为空白返回 `ErrInvalidLabel`，被拒绝的检查点不占用镜像名额。
2. 清单中的进程必须父进程先于子进程，同一层级按进程号升序；子进程的父进程不在集合里返回 `ErrOrphanProcess`。
3. 单进程打开文件数超过配置上限返回 `ErrTooManyOpenFiles`，命名空间数量超过上限返回 `ErrTooManyNamespaces`，两者都在写盘前判掉。
4. 镜像份数受硬顶约束，超出返回 `ErrImageQuota`，不得挤掉已有镜像；`Prune` 只保留最新若干份，被裁掉的镜像查询时返回 `ErrImageNotFound`。
5. 清单要记录内核版本、架构、打开文件总数、外部挂载表以及每个进程的信号状态，`Signals` 以进程名为键、信号按声明顺序用逗号连接，`Inspect` 返回这些字段的独立副本。
6. 恢复前先做预检：目标主机名为空返回 `ErrInvalidTarget`，目标内核或架构与镜像不一致时整份拒绝并返回 `ErrIncompatible`，且不创建会话。
7. 目标命名空间里进程号已被占用时，按空闲号重映射，不覆盖目标机上现有进程。
8. 外部挂载一律按绑定表替换成目标机上的路径，不假设镜像里记录的宿主路径仍然存在。
9. 恢复中途失败时按已创建进程的逆序回滚，撤掉本轮建出的全部资源，不留半恢复的命名空间。
10. 同一镜像重复恢复按会话幂等，返回首次创建的会话；同一会话重复提交幂等，回滚后会话移出会话表、再次回滚返回 `ErrSessionNotFound`，已提交的会话回滚返回 `ErrSessionCommitted`。
11. 状态导出只保存镜像索引、绑定表与会话进度，不保存进程内存内容；载荷损坏返回 `ErrBadState`，且不破坏现有可用状态。
12. 会话数量受上限约束，超出返回 `ErrSessionQuota`；检查点、恢复、提交与回滚共用同一临界区，并发调用不得产生重复会话或半份状态。

硬约束：检查点写入与状态导出必须原子完成，导出期间不得看到半份镜像索引；恢复按镜像幂等，同一镜像并发恢复只能产生一个会话；会话与镜像数量都是硬上限，不能靠追加绕过；重启后凭导出的快照恢复出相同的镜像索引、绑定表与会话进度。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发恢复与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-sys-virt2-01`
包名：`task`
实现文件：`checkpoint_restore_coordinator.go`
测试目录：`tests/`
