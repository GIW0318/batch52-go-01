内容中台在一周内把同一篇通稿收进了四个簇，推荐位因此重复露出；另一批营销页只差一个尾词，却被判成完全不同的页面，去重形同虚设；索引扩容到上限后，运维清理时把某个簇删掉一半，剩下的成员各自成簇，代表页也跟着乱跳。请在模块 `gsb/batch52-go-data-crawl2-05` 的 `near_duplicate_gate.go` 中补全 `NearDuplicateGate`，包名 `task`，测试经 `gsb/batch52-go-data-crawl2-05` 导入。

关键签名：

```go
NewNearDuplicateGate(cfg Config) *NearDuplicateGate
SetNow(now time.Time)
SetThreshold(bits int) error
SetSource(source string, weight int) error
Fingerprint(text string) (Sig, error)
Compare(a, b Sig) (int, error)
Ingest(id string, text string) (Verdict, error)
Admit(id string, sig Sig) (bool, error)
Representative(clusterID string) (string, error)
Merge(clusterA, clusterB string) error
Evict(n int) int
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Fingerprint` 把正文分句取词片后哈希成六十四位签名，同一文本必须得到相同结果，宽度固定为六十四；没有有效词片时返回 `ErrEmptyText`。
2. `Compare` 只接受宽度一致的签名，宽度为零或不一致返回 `ErrSigMismatch`；返回值为汉明距离，必须对称且落在零到六十四之间。
3. `SetThreshold` 接受零到六十四，越界返回 `ErrInvalidThreshold`；距离小于等于阈值的页面判为重复，恰好等于阈值也必须判重复，不得因比较顺序落到不同簇。
4. `SetSource` 要求来源名非空白、权重非负，否则返回 `ErrInvalidSource`；来源数超过 `MaxSources` 返回 `ErrSourceLimit`。页面编号中第一个冒号前的前缀表示来源，未登记来源按零权重处理。
5. `Ingest` 要求页面编号非空白，否则返回 `ErrInvalidPageID`；同一编号重复入库返回 `ErrPageExists`；首个页面建立新簇并计入 `Stats().Admitted`，返回的裁决要带上页面编号、簇编号与是否重复。
6. 查询只在签名分带的同带候选里比对，取距离最近且不超过阈值的簇加入，距离相同按簇编号升序；同带候选为空或距离都超过阈值时必须回退整表比对，不得因分带漏掉阈值内的候选；重复裁决的 `Distance` 记录实际汉明距离，新建簇记为负一；`Admit` 接收算好的签名，新建簇返回真、判重返回假。
7. 空正文或去噪后没有有效词片的页面不进索引，直接按独立页放行，不占用簇编号，也不参与后续比对。
8. 每个簇保留一个代表页：按来源权重从高到低选，权重相同取抓取时间更早者，再相同取页面编号更小者；簇内新页只记成员，不替换代表，除非代表页失效；`Stats` 的 `Pages`、`Clusters`、`Duplicates` 分别给出入库页数、簇数与判重页数。
9. `Merge` 合并两个簇，编号不存在返回 `ErrUnknownCluster`，自合并返回 `ErrMergeSelf`；合并成功后代表页按权重与抓取时间重新选出，原来的两个代表都可能被替换。
10. `Evict` 在参数非正时返回零，否则按簇成员数从少到多、最后访问时间从旧到新淘汰整个簇，返回被移除的页面数；任何情况下不得把簇拆散，`Stats().Evicted` 记录淘汰簇数。
11. 索引容量、分带数与每簇成员上限都是硬上限；容量满时先整簇淘汰再插入，簇成员满后新页另开新簇，不能无限追加。
12. `Snapshot` 覆盖阈值、来源权重、簇表、成员、代表标记与计数，`Restore` 整份替换并重建分带索引；载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前索引。

硬约束：入库、准入、合并、淘汰与快照共用同一临界区，同一文本的并发入库只能产生一个簇，代表页与成员数不得出现撕裂；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发入库与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
