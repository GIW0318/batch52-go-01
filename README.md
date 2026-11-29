# ApiVersionRouter

接口网关切成多版本并行后，订单服务在周五大促前出现一批莫名的 404：同一批客户端有的按 1.0 的字段返回，有的走 1.1 的新结构，回滚开关拨回旧版本也没有生效；运维还发现公告已下线的版本仍能被调用，而请求同时带路径版本和请求头版本时，网关悄悄选了其中一个，谁也不知道依据是什么。请在模块 `gsb/batch52-go-app-server2-02` 的 `api_version_router.go` 中补齐 `ApiVersionRouter` 的解析、路由与下线链路，包名 `task`，测试经 `gsb/batch52-go-app-server2-02` 导入。

关键签名：

```go
NewApiVersionRouter() *ApiVersionRouter
SetNow(at int64)
Register(v Version) error
Resolve(req Request) (Version, error)
Route(req Request) (Handler, error)
Deprecate(v string, d Deprecation) error
Sunset(v string, at int64) error
Supported() []Version
Fallback(from string) (string, error)
Explain(req Request) (Trace, error)
SetDefault(v string) error
ExportState() ([]byte, error)
ImportState(data []byte) error
```

需要修好的行为：

1. 注册时主版本至少为 1、次版本不小于 0、路由表至少一条且路由名非空不重复，违反返回 `ErrInvalidVersion`；同一主次版本重复注册返回 `ErrDuplicateVersion`。
2. 注册版本数与单版本路由数是硬上限，超限返回 `ErrLimitExceeded`，被拒绝的注册不得占用名额，`Supported` 也看不到它；未配置时按版本数 32、单版本路由 64、弃用窗口 86400 秒、提示长度 128 字节执行。
3. 版本可从路径 `/v1.2/...`、请求头 `1.2`、查询参数 `1.2`、内容协商 `application/vnd.<vendor>.v1.2+json` 中解析；`Trace.Source` 依次记为 `path`、`header`、`query`、`accept`、`default`；四者都没有时使用默认版本，没有默认版本返回 `ErrNoDefault`。
4. 显式来源按路径、请求头、查询参数从强到弱排序；内容协商最弱，只在三者都缺省时生效，显式来源存在时不改变结果。
5. 多个显式来源同时给出不同版本时整次拒绝并返回 `ErrVersionConflict`，不能按出现顺序取第一个。
6. 未注册的版本返回 `ErrUnknownVersion`；弃用版本在下线时刻之前仍可服务并在 `Explain` 里带出弃用标记，下线之后返回 `ErrVersionSunset` 且不回退到其他版本。
7. 版本按主次号比较，版本文本固定为主版本点次版本；同一主版本内缺路由时只回退到最近的次版本，不跨主版本猜测，`Fallback` 同样受这条约束。
8. `Route` 在解析出的版本里查路由，命中返回版本文本与路由名；可回退范围内都没有该路由时返回 `ErrRouteNotFound`。
9. `Deprecate` 校验版本存在、提示非空且不超过长度上限，超长返回 `ErrHintTooLong`；`Sunset` 校验时刻不早于当前时刻且不超出窗口上限，违反返回 `ErrInvalidDeprecation`。
10. 快照保存版本表、弃用计划、下线时刻与默认版本；损坏载荷返回 `ErrBadSnapshot` 且不破坏当前状态，恢复后解析优先级与下线时刻保持一致；被拒绝的默认版本不得改变现有默认。
11. 注册、下线与默认版本切换即时生效，进行中的请求按开始时的解析结果完成；`Supported` 按主次号升序返回，并发解析同一请求结果一致。

硬约束：解析、路由、注册与下线共用同一临界区，并发的注册与解析不得看到半份版本表；快照导出必须原子读取，导入要么全成要么全不成；版本数、单版本路由数、弃用窗口与提示长度都是硬边界。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发解析与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-app-server2-02`，包名 `task`，实现文件 `api_version_router.go`，用例位于 `tests/`。
