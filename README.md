# batch52-go-data-analysis2-04

Module path: `gsb/batch52-go-data-analysis2-04`. Package: `task`.

## Problem Statement

主数据平台合并客户时，同一个手机号在三个来源里被拆成了三个“人”，客服合并后第二天又自动裂开；另一些本该进人工复核的模糊记录，却因为一条待审候选被算进了簇，整个客户被错误合并。请在模块 `gsb/batch52-go-data-analysis2-04` 的 `record_linkage_clusterer.go` 中补齐 `RecordLinkageClusterer`，包名 `task`，测试经 `gsb/batch52-go-data-analysis2-04` 导入。

关键签名：

```go
NewRecordLinkageClusterer() *RecordLinkageClusterer
DefineBlocking(keys []string) error
AddRecord(r Record) (ID, error)
Candidates(r Record) ([]ID, error)
Score(a, b ID) (Match, error)
Link(a, b ID) error
Unlink(a, b ID) error
Resolve(id ID) (Cluster, error)
MergeClusters(a, b string) error
Split(cluster string) error
Explain(a, b ID) (Trace, error)
Snapshot() ([]byte, error)
Restore([]byte) error
```

行为要求：

1. 阻塞键必须非空且不能是空白串，否则返回 `ErrNoBlockingKeys`；未声明阻塞键时 `AddRecord` 与 `Candidates` 都直接拒绝。
2. 记录号按加入顺序生成固定宽度的升序编号，簇标识取成员中最小的记录号；记录总数超过上限返回 `ErrRecordLimit`，被拒绝的记录不得占用编号。
3. 阻塞键按归一化后的字段值组合生成，大小写与首尾空白不同的同名值要落进同一个桶；缺失阻塞字段的记录统一进空值桶，不能与普通值混桶。
4. 候选只从相同阻塞键的桶内产生，`Candidates` 按记录号升序返回并受单记录候选数上限约束，只给计数不算完成。
5. 成对评分按字段权重累加：两边都有且归一化后相等记满分，都有但不同记零分，任一侧缺失按惩罚扣分；总分落在自动合并区间直接连接，落在复核区间进入待审队列，低于复核阈值给出拒绝。
6. 簇合并用并查集做传递闭包，但只沿已确认链接扩散，待复核候选不参与合簇；一条待审记录不能因为同桶就出现在任何簇里。
7. `Link` 只接受已存在的记录，重复连接或已连通的记录返回 `ErrAlreadyLinked`；`Unlink` 只撤销点名的那条链接，找不到返回 `ErrLinkNotFound`，其余成员的连通关系保持不变。
8. `Split` 只撤销簇内最后建立的那条确认链接，其他成员之间的连通关系保持不变；簇号不存在返回 `ErrUnknownCluster`，簇内没有链接返回 `ErrNothingToSplit`。
9. `MergeClusters` 要求两个簇号都存在且不同，同簇返回 `ErrSameCluster`，未知簇号返回 `ErrUnknownCluster`；合并后簇标识取两个簇最小成员号里更小的一个。
10. 代表记录按来源优先级从高到低挑选，优先级相同时取字段完整度更高的记录，再相同才按记录号升序，选取结果与记录加入时间无关。
11. `Explain` 给出两条记录的阻塞键、评分、判定与是否已连通，评分口径必须与 `Score` 完全一致；任一记录不存在返回 `ErrUnknownRecord`。
12. 记录数、单簇成员数、单记录候选数与待审队列长度都是硬上限，超限返回 `ErrClusterSize` 或对应错误而不是静默截断；快照保存记录、已确认链接、待审项与代表记录，恢复后簇标识与代表记录不变，载荷损坏返回 `ErrBadSnapshot`。

硬约束：合簇、拆簇与链接登记串行执行，查询读取一致视图，不能看到半个簇；待审队列只做候选登记，不得因它改变任何簇的成员；上限是硬边界，拒绝而不是截断。

验收：在包目录执行 `go test ./...`，15 条用例必须全过；不得修改用例、跳过或按固定输入写死结果；并发合簇与恢复后代表记录请自行构造场景核验，只做本地实现。

## Run

```bash
go test ./...
```
