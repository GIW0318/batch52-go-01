# batch52-go-data-crawl-05 / table_grid_extractor

模块路径：`gsb/batch52-go-data-crawl-05`
包名：`task`
实现文件：`table_grid_extractor.go`
用例目录：`tests/`

## 题面

财务共享中心把票据扫描件接进抽取流水线之后，报表里的金额总是错列：同一张票据的合计跑到了备注列，另一些行的内容整体左移，签字栏被挤进了描述列；还有一些跨两列的表头被拆成了两个词，下游按列名取值全部取空。范围锁定在模块 `gsb/batch52-go-data-crawl-05` 的 `table_grid_extractor.go`，包名 `task`，类型 `TableGridExtractor`，测试经 `gsb/batch52-go-data-crawl-05` 导入。

关键方法签名保持如下：

NewTableGridExtractor(cfg GridConfig) *TableGridExtractor
AddPage(page string) error
AddBox(page string, box Box) error
Build(page string) (*TableGrid, error)
Grid(page string) (TableGrid, bool)
Rows(page string) int
Cols(page string) int
CellAt(page string, row, col int) (Cell, bool)
Spans(page string) []Span
Confidence(page string) float64
Columns(page string) [][2]float64
Validate(page string) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 页标识为空白返回 `ErrPageRequired`，重复建页返回 `ErrPageExists`；向未登记的页加框返回 `ErrPageNotFound`，框标识为空白返回 `ErrBoxRequired`。
2. 单页框数达到上限后再加框返回 `ErrPageFull`，不得静默丢弃已有框。
3. 列区间由所有框的左边界聚类得到，间距小于列间距阈值的左边界合并成一列并按位置升序排列；两列被合并时框内文字仍按原阅读顺序保留，不得重排。`Columns` 按顺序给出每列的起始与结束。
4. 行按框的纵向中心聚类，中心差小于行容差视为同一行，聚类结果与框的输入顺序无关。
5. 一个框落在几列上就记几列跨度，落在几行上就记几行跨度；跨度大于一的框要出现在 `Spans` 里，被覆盖的格子留空，不得把框内文字拆到相邻格。跨行与跨列同时出现时按矩形跨度表达，不支持非矩形合并。
6. 同一格落入多个框时取面积最大的作为正文，其余文字放进该格的备注，不得丢弃。
7. 某一行缺少某列的框时该位置留空，后续框不得左移压缩列序，空列要保留以维持列序。
8. 列数超过上限时把最右侧的多列合并成一列溢出列，标记 `Overflow` 并按配置的溢出惩罚降低整体置信度。
9. 页面倾斜超过阈值时不做几何校正，只在结果中标记倾斜并降低整体置信度。
10. 单元格置信度取该格正文框的置信度，整体置信度取所有非空格子的平均值；页面没有任何框时构建返回 `ErrEmptyPage`，构建之前调用 `Validate` 返回 `ErrNotBuilt`。
11. 构建必须确定，同一组框无论加入顺序如何，行列数、每格文字与跨度都要一致。
12. 快照保存列区间与行聚类结果，恢复后可以继续加框并重新构建；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前页。

硬性约束：单页框数与列数都是硬上限，溢出只能按规定的合并方式降级，不能悄悄丢框；构建对同一组输入必须给出逐格一致的结果，先加框还是后加框都不改变输出；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；重建后的行列一致性请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
