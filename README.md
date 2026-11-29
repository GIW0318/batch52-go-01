# 虚拟固件变量存储

固件升级之后，运维在虚拟机上连续发现了三类问题：一批机器重启后安全启动变量整批消失，回滚到上一个版本也没能找回；另一批机器的认证变量被旧签名重新覆盖，单调计数器不升反降；还有一批机器删掉变量后磁盘占用只涨不降，回收动作像是不存在。请在模块 `gsb/batch52-go-sys-virt2-03` 的 `nvram_variable_store.go` 中补全 `NvramVariableStore`，包名 `task`，测试通过 `gsb/batch52-go-sys-virt2-03` 导入。

关键签名：

```go
NewNvramVariableStore(cfg Config) *NvramVariableStore
DefineStore(id string, size int) error
Get(store, guid, name string) (Variable, error)
Set(store string, v Variable) error
Delete(store, guid, name string) error
Enumerate(store string, filter Filter) ([]Variable, error)
AuthUpdate(store string, v Variable, sig Signature) error
Reclaim(store string) (int, error)
SetTime(t int64) error
Stores() []string
ExportState() ([]byte, error)
ImportState(data []byte) error
```

行为要求：

1. 存储标识不能为空，重复定义返回 `ErrStoreExists`，容量非正返回 `ErrInvalidStoreSize`；存储数量受上限约束，超出返回 `ErrStoreQuota`。
2. 变量以厂商 GUID 与名称组成键，两者为空的写入返回 `ErrInvalidVariable`；未定义的存储返回 `ErrStoreNotFound`。
3. 单变量长度超过上限返回 `ErrVariableTooLarge`，变量数超过上限返回 `ErrVariableQuota`，剩余空间不足返回 `ErrStoreFull`，三者都不得截断数据或挤掉旧变量。
4. 属性区分非易失、启动服务、运行时访问、认证与时间认证；同一键重复写入按属性合并，已认证的键不能走普通写入，否则返回 `ErrAttributeConflict`。
5. 认证更新要求签名有效，签名无效返回 `ErrSignatureInvalid`；变量必须带认证属性，否则返回 `ErrAttributeConflict`。
6. 认证计数器必须严格递增，等于或小于当前值返回 `ErrCounterNotMonotonic`；时间认证变量只接受严格更新的时间戳，等于当前值也拒绝。
7. 认证更新失败不改变原变量，也不推进单调计数器。
8. 删除只打标记，枚举立即看不到该变量，空间要到下一次回收才释放；回收只处理已删除或未提交的槽位，返回释放条数。
9. 枚举按 GUID 与名称排序，支持按 GUID、名称前缀与运行时访问过滤，读取期间只看到一致视图。
10. 同一存储的写入串行，认证更新与普通写入共用同一临界区；命名空间之间互不可见，跨存储查询不得串数据。
11. 状态快照保存变量元数据、计数器与删除标记，不保存签名私钥；载荷损坏返回 `ErrBadState`，且不破坏现有可用状态。
12. 存储容量、单变量长度、变量数与回收批次都是硬上限；非法时间值返回 `ErrInvalidTime`，当前时间只能由 `SetTime` 推进。

硬约束：同一存储的写入必须串行，枚举与写入并发时只能看到完整旧视图或完整新视图；重启后凭导出的快照恢复出全部变量、计数器与删除标记，认证单调性不得回退；容量与条数都是硬上限，任何入口都不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发写入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-sys-virt2-03`
包名：`task`
实现文件：`nvram_variable_store.go`
测试目录：`tests/`
