# batch52-go-safety-vuln-04

模块路径 `gsb/batch52-go-safety-vuln-04`，包名 `task`，实现文件 `shadow_api_discoverer.go`，测试位于 `tests/test_shadow_api_discoverer_test.go` 并以 `gsb/batch52-go-safety-vuln-04` 导入。

接口治理周报上出现两张互相矛盾的图：一张说影子接口有四十多个，另一张说只有七个。追下去发现同一批访问记录里，`/orders/1001` 与 `/orders/1002` 被当成两个端点分别统计，带查询串的同一路径又各算一次，末尾多一个斜杠也被拆开；登记清单里长期没有任何流量的老接口，有人直接标成已下线，结果上线检查时又被调用打脸。另一个争议是某个模板下新出现了一个未登记的方法，团队把整个端点判成影子并通知下线，业务方拿出登记记录反驳说模板本身是登记过的。请在模块 `gsb/batch52-go-safety-vuln-04` 的 `shadow_api_discoverer.go` 里把 `ShadowApiDiscoverer` 的归一、聚类与比对做对，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln-04` 导入。

关键签名：

```go
NewShadowApiDiscoverer(cfg Config) *ShadowApiDiscoverer
Ingest(rec Record) error
Normalize(path string) (Template, error)
Cluster(tmpl Template) (Endpoint, error)
Register(spec []Spec) error
Compare(tenant string) ([]Delta, error)
Classify(endpoint string) (State, error)
Promote(endpoint string, spec Spec) error
Retire(endpoint string, reason string) error
Report(tenant string) (Summary, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 访问记录必须带租户、方法与路径，缺任一项返回 `ErrInvalidRecord`；方法不在允许集合返回 `ErrInvalidMethod`。
2. 路径归一：纯数字段替换为 `{id}`，UUID 替换为 `{uuid}`，长度不小于 16 的十六进制段替换为 `{hex}`，以 v 加数字开头的版本段保留原样；空路径返回 `ErrInvalidPath`，路径必须以斜杠开头。
3. 只差末尾斜杠或查询串的记录归到同一端点，不产生两条。
4. 端点身份由方法加空格加模板共同决定（例如 `GET /users/{id}`），同一模板的不同方法算两个端点；归一幂等，重复归一不改变结果，`Cluster` 按模板汇总命中数。
5. 登记清单拒绝重复条目，同租户同方法同模板第二次登记返回 `ErrDuplicateSpec`；登记路径同样要归一。
6. 与登记清单比对分出新出现、未登记但存在、登记了却长期无流量、方法不一致四类，类别码分别用 `new`、`unregistered`、`dormant`、`method_mismatch`；未登记但存在的端点状态为 `shadow`，登记且有流量的为 `registered`。
7. 登记清单里存在但窗口内无任何流量的端点判为沉睡，不直接判为下线。
8. 同一模板下新增了未登记的方法只标记方法不一致，不把整个端点判成影子。
9. 沉睡按配置的窗口数判定，不看最后一次时间点；窗口内首次出现的未登记端点归为新出现。
10. 报告按租户给出端点总数、影子数、沉睡数与方法不一致数，同一份记录重复计算数值不变。
11. 快照覆盖访问记录、端点与登记清单，恢复后比对结论与恢复前一致，载荷损坏返回 `ErrBadSnapshot`。

硬约束：`Ingest` 会被多个采集协程并发调用，同一模板的命中计数必须精确，不能丢记录也不能重复计数；端点表与登记清单各有容量上限，超出报错而不是静默淘汰；快照读取与并发写入互斥，恢复只做整份替换。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结论；并发采集与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径与包名：`gsb/batch52-go-safety-vuln-04`，全部导出类型与方法都在 `package task` 的 `shadow_api_discoverer.go` 中声明。
