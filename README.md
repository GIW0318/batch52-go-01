周五晚高峰，运营后台的订单列表翻到第三页突然回到第一页，客服在同一秒刷新两次又看到同一批订单，导出任务因此重复处理了十几笔退款。排查发现游标是拼接出来的明文，换一个集合同样能接着翻，翻页方向改了也照单全收；集合清空重灌后，旧链接还能把已经删除的订单翻出来。请在模块 `gsb/batch52-go-app-server-01` 的 `cursor_page_encoder.go` 中修复 `CursorPageEncoder`，包名 `task`，测试通过 `gsb/batch52-go-app-server-01` 导入。

关键签名：

```go
NewCursorPageEncoder() *CursorPageEncoder
SetSecret(secret []byte) error
SetMaxSize(n int) error
SetPageLimit(n int) error
SetTTL(d time.Duration) error
SetNow(now time.Time)
Add(item Item) error
Count(collection string) int
Encode(k Key) (string, error)
Decode(cursor string) (Key, error)
Page(req PageRequest) (PageResult, error)
After(collection string, k Key, limit int) ([]Item, error)
Invalidate(collection string) int
Explain(cursor string) (Key, error)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 未配置密钥时不得签发游标，返回 `ErrNoSecret`；密钥少于 16 字节、页上限小于 1、游标字节上限小于 64、存活期非正，一律返回 `ErrInvalidConfig` 且不改变已有配置。
2. `Encode` 要求集合名、排序键、唯一键都非空白，否则返回 `ErrInvalidKey`；游标必须携带集合名、排序键、唯一键、方向、代次与过期时刻，并附消息认证码，编码结果超过字节上限返回 `ErrCursorTooLong`。
3. `Decode` 对截断、非 Base64、字段缺失返回 `ErrMalformedCursor`，认证码不符返回 `ErrBadSignature`，超过存活期返回 `ErrCursorExpired`；解码成功要回填过期时刻。
4. `Explain` 与 `Decode` 共用解析规则，但忽略过期判定，供支持人员查看游标内容；认证码不符仍然拒绝。
5. `Page` 在游标为空时从集合开头取页；游标有效时从游标位置之后严格继续，返回条数不超过请求上限，并把末条记录的键重新编码为下一页游标，最后一页不返回下一页游标。
6. 排序按排序键升序、同排序键按唯一键升序；请求下降序时两段比较一起反转，页与页之间不得出现重复或漏项。
7. 游标绑定集合名与方向，签名有效但用于另一个集合或相反方向必须在 `Page` 中拒绝，返回 `ErrCursorScope`，且不得改动该集合的任何记录。
8. 同一排序键出现多条记录时，跨页边界只能由唯一键决定先后，不能按插入顺序或遍历顺序推进，否则相邻页会重复或断裂。
9. 页大小超过配置上限时按上限返回并在结果里标记截断，不报错也不返回空页；请求上限非正返回 `ErrInvalidLimit`。
10. `Add` 拒绝空白字段返回 `ErrInvalidKey`，同一集合内排序键与唯一键都相同返回 `ErrDuplicateItem`，重复添加不得覆盖原有载荷。
11. `Invalidate` 递增该集合代次并返回受影响的未过期游标条数，旧游标再次用于 `Page` 返回 `ErrCursorRevoked`；新签发的游标不受影响。
12. `Stats` 统计签发、成功解码、被拒与过期数量；`Snapshot` 覆盖记录、代次、已签发游标与统计，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且保留原状态。

硬约束：分页读取、追加、作废与统计共用同一临界区，任何一次 `Page` 只能看到完整快照；游标字节上限与页上限都是硬顶；快照必须一次性读取，恢复要么全成要么全不成；服务重启后凭快照继续使用未过期游标，不要求调用方重新翻页。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发翻页与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-app-server-01`；包名：`task`；实现文件：`cursor_page_encoder.go`；测试文件：`tests/test_cursor_page_encoder_test.go`。
