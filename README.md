# batch52-go-data-crawl-03 / schema_drift_detector

模块路径：`gsb/batch52-go-data-crawl-03`
包名：`task`
实现文件：`schema_drift_detector.go`
用例目录：`tests/`

## 题面

采集侧的宽表这周连续告警：同一批商品记录里新增了三个字段，监控却一条都没报；另一个数据源的字段类型从整数放宽成浮点之后，告警风暴刷了几百条，值班同学直接把订阅关了；更糟的是声明表更新过一次，旧窗口的统计被当成新声明下的漂移继续上报，整晚都在追根本不存在的字段消失。范围锁定在模块 `gsb/batch52-go-data-crawl-03` 的 `schema_drift_detector.go`，包名 `task`，类型 `SchemaDriftDetector`，测试经 `gsb/batch52-go-data-crawl-03` 导入。

关键方法签名保持如下：

NewSchemaDriftDetector(cfg DetectorConfig) *SchemaDriftDetector
Declare(source string, fields []FieldDecl) error
Observe(source string, record map[string]any) error
Flush(source string) []DriftEvent
Drift(source string) []DriftEvent
Report(source string) (SourceReport, error)
Reset(source string) int
SetTolerance(source string, rate float64) error
FieldStat(source, path string) (FieldStat, bool)
Sources() []string
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 数据源为空白返回 `ErrSourceRequired`；字段路径为空白、类型未知或同一路径重复声明返回 `ErrInvalidField`；被拒绝的声明不得留下任何跟踪状态。
2. 未声明就观测返回 `ErrSourceNotDeclared`；空记录返回 `ErrEmptyRecord`，被拒绝的记录不计入观测条数。
3. 字段路径按点号嵌套展开，嵌套对象只产生叶子路径，容器本身不单独成字段；数组元素归并到同一路径，对象数组展开成元素的字段路径，标量数组只记一条数组类型。
4. 窗口按观测条数固定，与时间无关；每满一个窗口就结算一次并把窗口号加一，结算出的事件带上当时的窗口号。
5. 声明之外的字段计为新增漂移，严重度一；同一窗口内同一字段同一类漂移只计一次，不随出现次数重复上报。
6. 类型放宽只沿整数到浮点、标量到数组的方向单向推进；出现回退或跨类型改写单独记为类型冲突，严重度三，放宽事件严重度二。
7. 同一字段在同一窗口里既算新增又出现放宽时，只按严重度更高的一条上报，但两类计数都要保留。
8. 缺失率超过容忍度的字段要在窗口结算时产出缺失事件；低于容忍度只累加缺失计数，不产生事件。
9. 一个窗口内的事件数量超过告警配额时只产出一条合并告警，类型为 `quota_exceeded`，不再逐条下发。
10. 每个数据源跟踪的字段数有上限，超出上限的新字段进入溢出列表并只保留计数，不再参与跟踪。
11. `Report` 给出观测总数、当前窗口号、字段数、溢出数与每个已跟踪字段的累计缺失率；`FieldStat` 给出命中次数、缺失次数与各类漂移计数；`Reset` 丢弃该数据源的全部状态并返回被丢弃的跟踪字段数，未登记的数据源返回零。
12. 重新声明只替换声明表，旧窗口的统计保留但不参与新声明下的漂移判定；快照保存窗口计数与告警去重键，恢复后不得重复发出已经发过的告警，载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬性约束：声明、观测、结算与快照共用同一把锁，并发观测下的观测条数与窗口号必须一致，不得出现半份窗口状态；快照必须原子读取，恢复要么全成要么全不成；窗口长度、字段上限与告警配额都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发观测与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
