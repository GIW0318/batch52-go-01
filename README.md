# batch52-go-infra-cloud-02 / volume_binding_arbiter

模块路径：`gsb/batch52-go-infra-cloud-02`
包名：`task`
实现文件：`volume_binding_arbiter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-cloud-02` 导入实现）

## 题面

存储团队这周处理了三起工单：一位用户把声明改成指定卷名之后，系统仍然把另一块更大的卷挂了上去，业务按错误容量做了分区；另一个团队开了延迟绑定，声明在调度之前就占住了唯一一块合适的卷，同命名空间的另一个声明干等了两天；还有一批保留策略的卷在解绑后被重新放进可用池，旧数据被新租户覆盖。复盘发现，容量、访问模式与存储类三条匹配判断分散在不同代码路径，绑定与预留也没有统一记账。问题落在模块 gsb/batch52-go-infra-cloud-02 的 volume_binding_arbiter.go，包名为 task，类型 VolumeBindingArbiter，测试经 gsb/batch52-go-infra-cloud-02 导入。

关键方法签名保持如下：

NewVolumeBindingArbiter(cfg ArbiterConfig) *VolumeBindingArbiter
AddVolume(v Volume) error
AddClaim(c Claim) error
Candidates(claimID string) []Volume
Bind(claimID, volumeID string) (Binding, error)
Reserve(claimID, volumeID string) error
Release(volumeID string) error
Unbind(claimID string) error
Reclaim(volumeID string) (string, error)
SetDelayedBinding(on bool) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 卷标识为空白、容量非正或访问模式为空时 AddVolume 返回 ErrInvalidVolume，重复标识返回 ErrVolumeExists。
2. 声明标识为空白、申请量非正或访问模式为空时 AddClaim 返回 ErrInvalidClaim，重复标识返回 ErrClaimExists。
3. 可绑定要求容量不小于申请量、声明的访问模式是卷支持模式的子集、存储类一致、卷模式一致，缺一项就不能进入候选。
4. Candidates 只列出当前可用的卷，按容量升序排列，容量相同时按卷标识升序，顺序必须稳定。
5. 声明里写了卷名时只认那一个卷，容量不足时直接失败并返回 ErrNoMatch，不得回退到其它卷。
6. 延迟绑定开启且声明尚未确定节点时，声明保持未绑定，候选卷不被占用，其它声明可以先行绑定同一个卷。
7. Bind 与 Reserve 都是原子操作：卷已被其它声明绑定或预留时返回 ErrVolumeUnavailable，声明已有绑定时返回 ErrAlreadyBound。
8. 预留只能由同一个声明消费，绑定成功后 Binding 的容量写卷的实际容量而不是申请量；对不存在或匹配不上的卷返回 ErrNoMatch。
9. Release 把回收策略为删除的卷放回可用池并清掉声明绑定，对不存在卷返回 ErrVolumeNotFound，对未被占用的卷返回 ErrVolumeNotBound。
10. 回收策略为保留的卷在释放后不回到可用池，仍以已释放状态计入账目，容量不能被其它声明再次使用。
11. Unbind 清除声明的绑定关系并释放对应卷，未绑定的声明返回 ErrNotBound；Lookup 按声明标识返回当前绑定。
12. 快照保留卷、声明、绑定关系、预留与延迟绑定开关，恢复后账目与中断前一致；载荷损坏返回 ErrBadSnapshot 且不得破坏现有账本；Stats 汇总卷数、可用数、预留数、已绑定数与待绑定声明数。

硬性约束：预留与绑定必须在同一临界区完成，同一块卷不会被两个声明同时占用，并发绑定只能有一个成功；快照必须原子读取，恢复要么全成要么全不成，重启后容量账目、绑定关系与延迟绑定开关不得丢失；单声明的候选卷数、卷的访问模式数与快照体积都有硬上限，超限返回错误而不是无限追加。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发绑定与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
