# batch52-go-data-crawl-02 / content_fingerprint_deduper

模块路径：`gsb/batch52-go-data-crawl-02`
包名：`task`
实现文件：`content_fingerprint_deduper.go`
用例目录：`tests/`

## 题面

内容中台做近重复去重上线第一周就出了两类事故：同一篇通稿换了个页脚又进了一次库，下游报表的销量被算了两遍；另一批本该判为重复的转载稿因为正文里多了几行脚本和样式，指纹完全对不上，索引里塞进了一堆近似条目；运维把阈值调低之后，连主题完全不同的两篇文章也被判成重复，真实数据被直接压掉。范围锁定在模块 `gsb/batch52-go-data-crawl-02` 的 `content_fingerprint_deduper.go`，包名 `task`，类型 `ContentFingerprintDeduper`，测试经 `gsb/batch52-go-data-crawl-02` 导入。

关键方法签名保持如下：

NewContentFingerprintDeduper(cfg DeduperConfig) *ContentFingerprintDeduper
SetNow(now time.Time)
Tokens(text string) []string
Fingerprint(text string) ([]uint64, error)
Distance(a, b string) (int, error)
Add(id, text string) error
Query(text string) QueryResult
Remove(id string) error
Record(id string) (Fingerprint, bool)
Stats() DeduperStats
SetThreshold(threshold int) error
SetBands(bands int) error
Rebuild() int
Merge(data []byte) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 分词先整段剥掉脚本与样式块连同其中内容，再去掉其余标记，统一转小写，按非字母数字字符切分并折叠空白，Hello 与 World 这类词要按出现顺序落到同一序列。
2. 清洗后为空的文本返回 `ErrEmptyText`，长度不足下限的返回 `ErrShortText`，两类文本都不得进入索引；查询同一输入时分别返回原因 `empty_text` 与 `short_text`。
3. 指纹是六十四位位向量，按配置的带数等分并逐带取出桶键；相同文本的汉明距离为零，相似度与覆盖率都为一。
4. `Add` 记录原始长度与首次见到的时间，`Record` 要能读出桶键个数、原始长度与这两个时间点。
5. 查询先按桶键取候选，任一带的桶键相同即为候选，候选必须按记录标识去重后再逐条比较，同一条记录只允许比较一次，`Stats` 的比较计数要如实反映比较条数。
6. 汉明距离不超过阈值的候选中取距离最小的判为重复，返回首次出现的记录标识、距离与相似度；没有候选或距离全部超阈值时判为不重复且标识为空。
7. 正文相同只换页脚仍要判为重复，主题完全不同的文本必须判为不重复。
8. `SetThreshold` 只影响之后的查询，取值范围为零到六十四，越界返回 `ErrInvalidThreshold`，已写入的桶结构不重建。
9. 索引条数达到上限后按加入顺序淘汰最老的记录并累加淘汰计数，被淘汰的记录不再参与查询。
10. `Remove` 删除记录后该文本不再命中，重复删除返回 `ErrRecordNotFound`。
11. 同一内容被重复 `Add` 时只更新时间戳，不新增条目，重复计数要累加。
12. 带数调整需要重建索引，重建期间查询只覆盖已重建的部分并在结果里标注覆盖比例；快照保存桶表与淘汰游标，恢复后桶内顺序必须与写入顺序一致；两台机器各自导出快照后合并，同桶冲突按首次见到时间早者保留。

硬性约束：写入、淘汰与查询共用同一把锁，并发写入不得让条数超过上限或让桶表出现半条记录；快照必须原子读取，载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前索引；条数上限、阈值与最短长度都是硬边界，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发写入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
