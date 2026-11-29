广告归因后台的到达人数看板这周连续三次给出对不上的数字：同一个素材在三个采集节点各自维护一份草图，汇总任务把三份合成一份后，展示人数比明细去重重了四成；运营为了省内存把其中一份的精度参数从十四下调到十二，合并脚本当场报错退出；服务重启以后看板又退回全量重扫，前一天的累积全部丢失。请在模块 `gsb/batch52-go-data-analysis-01` 的 `hll_register_union.go` 中修正 `HllRegisterUnion` 的寄存器台账，包名 `task`，测试经 `gsb/batch52-go-data-analysis-01` 导入。

关键签名：

```go
New(precision uint8) (*HllRegisterUnion, error)
Precision() uint8
Dense() bool
Add(key string) error
Merge(other *HllRegisterUnion) error
Estimate() (uint64, float64)
Downgrade(p uint8) error
Reset() error
Encode() ([]byte, error)
Decode(payload []byte) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(payload []byte) error
```

行为要求：

1. 精度只接受 `MinPrecision` 到 `MaxPrecision`，越界返回 `ErrInvalidPrecision`；寄存器数量等于二的精度次方，`Precision` 和 `Stats` 里的形状字段都要如实反映。
2. 单个键超过 `MaxKeyBytes` 字节返回 `ErrKeyTooLong`，既不能记入累加次数，也不能改动任何寄存器；长度恰好达到上限的键必须接受。
3. 同一个键重复累加不改变任何寄存器，两次 `Estimate` 的结果逐位相等，但累加次数照常增长。
4. 寄存器值取哈希前导零个数加一，并按当前精度截断到可表示的最大值；估计值以调和平均为底，小基数区间改用线性计数修正，第二返回值是相对标准误差。
5. 空草图的 `Estimate` 返回零人数和零误差，不进入线性计数修正，`Stats` 的非零寄存器计数为零。
6. `Merge` 只接受精度相同的草图：精度不同返回 `ErrPrecisionMismatch`，空指针返回 `ErrNilSketch`，自合并返回 `ErrSelfMerge`；任何一种拒绝都不能改动两侧状态。
7. 合并按寄存器逐位取大，合并后的估计不得小于任一侧单独估计；合并次数只增加一次。
8. 精度下调只接受更小的目标精度，同精度或更高返回 `ErrInvalidDowngrade`，越界返回 `ErrInvalidPrecision`；成功下调后寄存器数量随之收缩。
9. `Reset` 清空全部寄存器并把重置次数加一，累加与合并次数保留，`Estimate` 回到零。
10. `Encode` 的字节内容只由寄存器内容决定，与累加顺序无关，逐字节可复现；把同一份载荷 `Decode` 到不同精度的实例返回 `ErrPrecisionMismatch`。
11. 载荷损坏、被截断或长度超过 `MaxEncodedBytes` 一律返回 `ErrBadSketch`，拒绝之后当前可用的寄存器与计数必须原样保留。
12. `Snapshot` 覆盖寄存器、表示形态与全部计数，`Restore` 整份替换；快照损坏返回 `ErrBadSnapshot`，同样不能破坏现场。

硬约束：`Add` 与 `Merge` 对同一实例串行执行，`Estimate` 只能看到一次完整累加之后的状态；编码与快照必须原子读取，不能读到半更新的寄存器；单键长度与编码字节数都是硬上限，超限拒绝而不是截断。稀疏表示只在条目较少时使用，条目增长到阈值后转换，转换与合并共用同一临界区。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发累加与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-data-analysis-01`，包名 `task`。
