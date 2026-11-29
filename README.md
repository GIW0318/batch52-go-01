# batch52-go-safety-vuln-05

模块路径 `gsb/batch52-go-safety-vuln-05`，包名 `task`，实现文件 `office_macro_analyzer.go`，测试位于 `tests/test_office_macro_analyzer_test.go` 并以 `gsb/batch52-go-safety-vuln-05` 导入。

内容安全网关上线后，一封带宏的报价单被判成安全放行，另一封正常的带宏模板却被整份拒绝，业务方两头投诉。复盘发现放行的那份把宏流压缩了一层，扫描器没解压就直接找关键字，什么都没找到就给了无风险；被拒的那份引用了一个外部模板，分析器一看到外链就整份放弃，连文档里其它部件都没看。还有一条规则吵得最凶：模块里只要出现 AutoOpen 这个名字就升到高危，可那份模板的 AutoOpen 挂在普通模块上，并不响应文档打开事件，误报堆了一整屏。请在模块 `gsb/batch52-go-safety-vuln-05` 的 `office_macro_analyzer.go` 里把 `OfficeMacroAnalyzer` 的包解析、宏流解压与入口判定做对，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln-05` 导入。

关键签名：

```go
NewOfficeMacroAnalyzer() *OfficeMacroAnalyzer
Open(doc []byte, limits Limits) (Bundle, error)
Parts(bundle Bundle) ([]Part, error)
Relations(bundle Bundle) ([]Edge, error)
Extract(bundle Bundle, name string) (Stream, error)
Decompress(stream Stream) ([]byte, error)
EntryPoints(module []byte) ([]Entry, error)
Scan(bundle Bundle) ([]Signal, error)
Grade(signals []Signal) (Level, error)
Explain(signal string) (Trace, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 包体不是合法的压缩容器、缺少部件清单或关系部件时返回 `ErrInvalidPackage`。
2. 部件数、单部件体积、整包体积分别受 `Limits` 硬顶约束，超限返回 `ErrPartLimit` 与 `ErrTotalBudget`，不允许边解析边扩容绕过。
3. 部件清单按名称升序稳定输出；取不存在的部件返回 `ErrPartNotFound`；`Part.Size` 是部件解压后的字节数。
4. 关系分内部引用与外部引用：边的起点是关系部件所属的源部件，终点是相对源部件目录解析后的目标，外部目标原样保留，`External` 为真，`Kind` 取关系类型地址的最后一段；外部模板、远程数据与可执行对象的边单独标记，外部引用只标记不阻断，文档仍继续分析其余部件。
5. 宏流以 deflate 编码存放，`Extract` 给出压缩载荷与编码，`Stream.Size` 是压缩载荷的字节数，`Decompress` 还原原文后再做源码级识别；解压失败的流标记为不可解析并给出 `unparsable_stream` 信号。
6. 解压预算按单条流与整个文档两级设限，单条流超预算只把该流标为不可解析，其余流照常分析。
7. 自动执行入口要求过程名与文档事件同时匹配：只有 `ThisDocument` 这类文档模块里的 `AutoOpen`、`Workbook_Open` 等过程才算入口，`Entry` 带模块名与事件名 `document_open`，仅有可疑过程名不单独升档。
8. 信号按代码与所属部件去重，同一文档内重复出现的相同信号按一条计：宏部件存在给 `macro_present`，命中自动执行入口给 `auto_exec`，源码出现 `Shell` 给 `shell_call`，出现远程下载调用给 `remote_fetch`。
9. 等级取最高信号而不是累加：无信号为 `none`，只有低危信号为 `low`，出现中危为 `medium`，出现高危即为 `high`。
10. 每个信号都能给出可复述的判定步骤，说明命中的部件与规则。
11. 快照覆盖已打开的文档与扫描结论，恢复后同一文档标识的部件清单与信号一致，载荷损坏返回 `ErrBadSnapshot`。

硬约束：`Open` 与 `Scan` 会被多个分析协程并发调用，同一份包体重复打开得到的部件清单与信号集合必须一致；单条流与整份文档的解压字节数都是硬上限，超出只降级该流不放弃整份文档；快照读取与并发分析互斥，恢复只做整份替换。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结论；并发分析与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径与包名：`gsb/batch52-go-safety-vuln-05`，全部导出类型与方法都在 `package task` 的 `office_macro_analyzer.go` 中声明。
