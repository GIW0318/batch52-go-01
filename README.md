# batch52-go-infra-cloud-01 / endpoint_slice_allocator

模块路径：`gsb/batch52-go-infra-cloud-01`
包名：`task`
实现文件：`endpoint_slice_allocator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-cloud-01` 导入实现）

## 题面

上个季度末，网关的实例列表每隔十几秒就整批换一次归属，连接池被反复拆建，延迟曲线跟着抖；同一周的滚动重启里，正在优雅退出的实例被立刻从列表摘掉，手里的长连接全被打断；还有一次服务声明把同一个端口名写了两个不同号码，发布之后一半节点的探活落到错误端口，值班同事只能回滚。复盘确认，端点切片的成员归属、分片容量和终止态端点的处理是三条各自为政的路径。问题落在模块 gsb/batch52-go-infra-cloud-01 的 endpoint_slice_allocator.go，包名为 task，类型 EndpointSliceAllocator，测试经 gsb/batch52-go-infra-cloud-01 导入。

关键方法签名保持如下：

NewEndpointSliceAllocator(cfg AllocatorConfig) *EndpointSliceAllocator
DeclareService(svc Service) error
UpsertPod(pod Pod) error
RemovePod(uid string) error
Rebuild(svc string) ([]Slice, error)
Slices(svc string) []Slice
SetMaxPerSlice(n int) error
SetTopologyMode(mode string) error
Drain(uid string) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 服务名称为空白、选择器没有任何标签或端口号码非正时整份声明被拒绝，分别返回 ErrInvalidService、ErrInvalidSelector 与 ErrInvalidPort，被拒声明不得留下任何切片。
2. 同一服务内同一个端口名对应两个不同号码时，整份声明被拒绝并返回 ErrPortConflict，已经发布的切片保持原样。
3. 端点标识或命名空间为空白、标签为空时 UpsertPod 返回 ErrInvalidPod，被拒端点不得进入任何切片。
4. 成员资格由标签选择器与就绪状态共同决定，两者都满足才计入切片；标签不匹配或未就绪的端点留在台账里，但不出现在切片中。
5. 已进入终止流程但仍在宽限期内的端点保留在切片里，Endpoint 的 Terminating 置为真并保留原有就绪标记，不立即摘除。
6. SetMaxPerSlice 只接受正数，非正返回 ErrInvalidLimit 并保持原值；容量调整后的首次重建按每片不超过上限切分，片数取上界。
7. 分片按端点标识的稳定哈希归属，重算时保持既有端点的归属不变，只有所在片超过容量上限或拓扑模式发生变化才迁移成员。
8. 拓扑模式只接受 none 与 zone，其它值返回 ErrInvalidTopologyMode；zone 模式下同一片内的端点必须同属一个可用区，Slice 的 Zone 字段写出该区。
9. Drain 把端点移出就绪集合，下一次重建后不再出现；端点不存在返回 ErrPodNotFound。
10. RemovePod 删除台账里的端点，重复删除按幂等处理并返回 nil；删除后重建结果同步收缩。
11. 每个切片携带服务的完整端口列表，名称、号码与声明顺序原样保留；切片版本号按服务单调递增，从一开始，重建失败不占用版本号。
12. 快照要保留服务声明、端点台账、当前容量与拓扑模式，恢复后重建结果与中断前一致；载荷损坏返回 ErrBadSnapshot 且不得破坏现有台账；Stats 汇总已声明服务数、切片总数与切片内端点总数。

硬性约束：同一服务的重建与单端点更新可以并发，重建必须在同一临界区内取到一致的端点视图，不得把半个端点表算进切片；快照必须原子读取，恢复要么全成要么全不成，重启后容量上限与拓扑模式不得丢失；单服务切片数、单切片端点数与端点总数都有硬上限，超限返回错误而不是无限追加。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发重建与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
