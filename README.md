# batch52-go-sys-virt-04

- 模块路径：`gsb/batch52-go-sys-virt-04`
- 包名：`task`
- 源文件：`pci_bar_allocator.go`

## 题面

一次固件升级后，PCI 热插拔开始出问题：一块双寄存器网卡只有一个寄存器被写上新地址，另一个仍是零，驱动加载到一半就报地址冲突；一块 64 位显卡被塞进了 32 位窗口留下的空洞，高 32 位被截断；窗口整理脚本还把另一个桥下的设备整体挪走，固定地址的网卡也被覆盖。相关实现位于 gsb/batch52-go-sys-virt-04 的 pci_bar_allocator.go，类型为 PciBarAllocator，请保持公开签名不变修正它。

公开接口：NewPciBarAllocator(Config) *PciBarAllocator、AddDevice(dev Device) error、RemoveDevice(id string) error、Attach(bus string, dev Device) (Assignment, error)、Detach(id string) (Assignment, error)、Allocate(id string) (Assignment, error)、Release(id string) error、Windows(bus string) []Window、SetWindow(bus, kind string, start, size uint64) error、Rebalance(bus string) ([]Assignment, error)、Stats() Stats、Snapshot() ([]byte, error)、Restore([]byte) error。

必须落到的行为：

1. 窗口分 mem32、mem64、pref32、pref64 四类；起始地址按 4KiB 对齐，大小必须是 2 的幂且不小于 4KiB，start+size 不得超过地址上限，否则报 ErrBadWindow。
2. 同一总线上同类窗口只能有一个，重复报 ErrWindowExists；不同类窗口地址范围也不得重叠，重叠报 ErrWindowOverlap；窗口数与单设备寄存器数超过上限分别报 ErrWindowLimit、ErrTooManyBars。
3. 设备号与总线名非空，至少一个寄存器；寄存器下标不重复且非负，大小是 2 的幂，宽度只能是 32 或 64，32 位寄存器大小不得超过 4GiB，否则报 ErrBadDevice、ErrNoBars 或 ErrBadBar。
4. 分配按寄存器下标升序处理，每个寄存器的对齐要求等于自身大小，在对应窗口内选择地址最低且能放下它的空洞，同一输入重复分配必须得到相同地址。
5. 一个设备的多个寄存器必须整体成功或整体回退：任一寄存器找不到空间时整台设备不能留下任何已写地址，报 ErrNoSpace。
6. 64 位寄存器只能落在 64 位窗口，即使 32 位窗口有足够空洞也不得降级；32 位寄存器不得占用 64 位窗口。
7. 可预取寄存器只能落在 pref 类窗口，不可预取寄存器只能落在非 pref 窗口；窗口类别与寄存器宽度、预取属性一起决定候选窗口。
8. Attach 在总线上登记设备并立即完成分配，总线没有可用窗口时报 ErrNoWindow 且不得登记半台设备；重复设备号报 ErrDeviceExists。
9. Allocate 只处理已登记但未分配的设备，重复分配报 ErrAlreadyAllocated；Release 只释放地址并保留设备，未分配设备报 ErrNotAllocated。
10. Detach 返回最后一次分配并连同设备一起摘除；设备仍有分配时 RemoveDevice 报 ErrDeviceBusy，未知设备报 ErrDeviceNotFound。
11. Rebalance 只移动同一桥下的设备，跨桥设备与固定分配保持原地址；重排按桥名与设备号确定顺序，先把可移动分配整体释放再按首次适配重建，返回结果按设备号排序。
12. Stats 汇总总线数、窗口数、设备数、已分配数与失败次数；快照要带窗口、设备定义、桥与固定标记和当前分配，坏负载报 ErrBadSnapshot，恢复失败不得破坏现有状态。

硬约束：所有入口要在同一把锁下完成窗口与分配的读改写，并发 Attach 不同设备时地址区间不得重叠，同一设备号只能有一个成功；单台设备分配失败必须回滚本次已经选中的所有区间，不能留下半套映射；重启恢复只依赖快照，不允许靠重放调用补齐；窗口数、单设备寄存器数与地址上限都是硬顶。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发热插拔与快照恢复自行构造场景验证；只做本地实现，不改动其它包。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
