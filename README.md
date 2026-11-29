# batch52-go-safety-vuln2-01

模块路径 `gsb/batch52-go-safety-vuln2-01`，包名 `task`，实现文件 `bucket_exposure_auditor.go`，测试位于 `tests/test_bucket_exposure_auditor_test.go` 并以 `gsb/batch52-go-safety-vuln2-01` 导入。

季度云资产盘点时值班工程师发现一件怪事：对象存储控制台上所有「公开读」开关都是关闭状态，外部扫描器却仍能从素材桶直接下载原图；同一份报表里这个桶又被标成完全私有。排查后确认，控制台只反映访问控制列表，桶策略里那条 Principal 为通配的授权、对象前缀上的单独放行、以及加密配置缺失，都没有进入同一张视图。更麻烦的是同事打开公共访问块后界面显示已经阻断，可被压制的授权来源没有留下任何记录，下一次策略评审又把同一个桶改回公开而无人察觉。请在模块 `gsb/batch52-go-safety-vuln2-01` 的 `bucket_exposure_auditor.go` 中把 `BucketExposureAuditor` 的登记、求值、解释、比对与快照能力补齐，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln2-01` 导入。

关键签名：

```go
NewBucketExposureAuditor() *BucketExposureAuditor
LoadBucket(cfg BucketConfig) error
RemoveBucket(name string) error
Buckets() []string
Evaluate(bucket string, p Principal, now int64) (Access, error)
Explain(bucket string, p Principal, now int64) ([]Source, error)
Diff(before, after []byte) ([]Change, error)
Waive(w Waiver) error
Waivers(bucket string) []Waiver
EncryptionGaps() ([]string, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `LoadBucket` 遇到空名称返回 `ErrInvalidBucket`；语句的 `Effect` 不是 `Allow` 或 `Deny` 返回 `ErrInvalidPolicy`，被拒绝的登记不得留下半份配置。删除未登记桶、对未登记桶求值都返回 `ErrUnknownBucket`；`Buckets` 按名称升序返回。

2. 匿名主体与已认证账号必须分别求值：ACL 的 `Public` 授权只对匿名主体产生公开结论，`AnyAuthenticated` 授权让已认证账号拿到读写但 `Access.Public` 必须为假。带 `DelegatedBy` 的跨账号委托请求要先展开到最终主体再求值，只看到第一层授权就判为受限不算数。

3. 公共访问块的 `BlockPublicACLs` 与 `BlockPublicPolicy` 要压制对应来源的公开授予，被压制的来源写进 `Access.Suppressed`，压制后不得再抬高读或写。

4. 桶策略里 `Principal` 为 `*` 的 `Allow` 语句对匿名主体生效；`s3:GetObject` 记读、`s3:PutObject` 记写、`s3:*` 同时授予两者；命中的 `SID` 按语句出现顺序写进 `Matched`。

5. 条件键只认 `aws:SourceIp`、`aws:SecureTransport`、`aws:SourceVpc` 三类，源地址落在网段内、传输已加密、网络边界相等才算条件满足。语句引用了不存在的条件键或未定义变量时整条判为无效并记进 `Explain` 的来源列表，不能退化成通配放行。

6. `Deny` 语句优先于所有 `Allow`：命中 `Deny` 的请求直接否决读写，压过 ACL、对象级与策略里的放行。

7. 对象级授权只对 `Principal.Prefix` 以该前缀开头的请求生效，前缀为空表示整桶；未匹配前缀的请求不得继承对象级授予。

8. 例外登记 `Waive` 必须绑定桶、主体与动作，只在该桶该动作上生效；`now` 小于 `ExpiresAt` 时把动作写进 `Access.Waived`，过期后 `Waived` 必须为空。

9. `Explain` 按 `acl`、`policy`、`object-acl` 三类来源给出导致结论的授权项，带 `SID`、压制标记与缺失的条件键；同一主体同一时刻重复求值，读写、公开与来源顺序完全一致。

10. `Diff` 接受两份快照，按桶、来源、语句与动作对齐，公开面新增记 `Opened`、收敛记 `Closed`，没有变化的不出现在结果里。

11. `EncryptionGaps` 列出声明为必需但算法为空的桶并按名称升序；`Snapshot` 与 `Restore` 要保存全部桶配置与例外登记，恢复后重新求值得到的读写与公开结论和保存前一致。

12. 并发约束：`LoadBucket`、`RemoveBucket` 与 `Evaluate` 可被多个审计协程同时调用，求值只能看到完整旧配置或完整新配置；`Restore` 与求值并发时不得返回半份状态。

验收口径：`go test ./...` 的 15 条用例必须全部通过，测试文件不得修改、跳过或按固定输入写死；并发与快照恢复自行构造场景验证；只做本地实现。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
