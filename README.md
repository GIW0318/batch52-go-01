制品平台在周五晚例行巡检时发现，一个已经在生产环境跑了三周的风险评分制品，其训练数据集在上游被标记为下架，但部署清单里它仍是可用状态；另一份由外部实验室签署的评估报告被直接当成准入依据，而签署人根本不在环境信任列表里。请在模块 `gsb/batch52-go-safety-other2-04` 的 `model_provenance_ledger.go` 中把 `ModelProvenanceLedger` 的登记、评估、准入与吊销补齐，包名 `task`，测试经模块路径导入。

关键签名：

```go
NewModelProvenanceLedger(cfg ProvenanceConfig) *ModelProvenanceLedger
RegisterDataset(ds DatasetRef) error
Register(rec ModelRecord) (Model, error)
Attest(modelID string, att Attestation, at time.Time) error
Admit(modelID, env string, at time.Time) (Admission, error)
Revoke(target RevokeTarget, reason string, at time.Time) (int, error)
Trace(modelID string) (Lineage, error)
Status(modelID string) (Model, bool)
Derive(parentID, childID, method string) error
Datasets() []DatasetRef
AdmissionsFor(modelID string) []Admission
Snapshot() ([]byte, error)
Restore(data []byte) error
```

需要修复的行为：

1. `Register` 必须给出制品摘要、训练数据集引用、代码提交与构建记录；缺摘要、缺数据集、缺代码、缺构建分别返回 `ErrInvalidDigest`、`ErrMissingDatasets`、`ErrMissingCode`、`ErrMissingBuild`，被拒登记不得占用编号。
2. 同一制品摘要只能对应一条来源记录；重复登记要逐项比对数据集、代码与构建记录，完全一致返回原记录，有差异返回 `ErrDigestConflict`，不得覆盖原记录。
3. 数据集引用必须先在台账登记；引用不存在的数据集返回 `ErrDanglingReference` 并指出断点，不得先登记制品后补来源。
4. 数据集来源用 `dataset:` 或 `model:` 前缀引用另一个数据集编号或制品摘要；来源图出现环时拒绝登记并返回 `ErrCycle`，`Trace` 也要报出环的位置。
5. `Attest` 只能挂在已登记且未吊销的制品上；评估报告要带名称、签署人、签发与失效时间，已失效的报告返回 `ErrEvidenceExpired`。
6. `Admit` 只接受 high-risk 与 restricted 两类环境，未知环境返回 `ErrInvalidEnv`；结论要带制品、环境、时间与原因列表。
7. 高风险环境要求来源完整、至少一份通过的评估且评估在有效期内；缺评估拒绝并给出 `no_passed_evidence`，评估过期给出 `evidence_expired`，不得默认放行。
8. 受限环境允许来源不完整或评估缺失，但已吊销制品一律拒绝，不得用受限环境绕过吊销。
9. 吊销制品要沿派生关系向下传播，吊销数据集要使所有引用它的制品失效并阻止派生制品继续部署，返回新失效的制品数；重复吊销只计一次。
10. 制品部署后被重新量化或蒸馏产生派生制品时，派生制品必须继承原制品的吊销状态，不能因为摘要不同而绕过。
11. 评估报告由第三方签署但签名者不在环境信任列表内时，记为证据不足并在原因里标出，而不是直接拒绝登记或准入。
12. 快照覆盖制品图、数据集登记、准入记录与吊销水位；`Restore` 整份替换，损坏载荷返回 `ErrBadSnapshot` 且不得破坏当前可用状态。

硬约束：准入与吊销共用同一临界区，吊销提交后新准入不得再放行；同一摘要并发登记只产生一条记录，重复登记不得改写已有来源；派生深度、数据集与制品数量、评估报告数量都有硬上限；快照必须原子读取，恢复要么全成要么全不成；进程重启后从快照恢复，吊销水位、派生关系与准入记录必须与中断前一致。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发登记、并发吊销与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
