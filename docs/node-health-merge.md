# 节点健康状态合并说明

一次上游超时不再立刻摘除节点，也不再被下一轮探测的单个成功直接拉回。
主动探测与被动发送失败合并为同一个按阈值与冷却期工作的状态机。

## 结构

| 位置 | 职责 |
| --- | --- |
| `discovery/health.go` | `NodeHealth` 状态机（可单独测试），持有计数、阶段、冷却期；时间从可替换的 `Clock` 读取 |
| `discovery/node.go` | `_BaseNode` 持有 `*NodeHealth`；`Status/Up/Down/Leave/ProbeSuccess/ProbeFail` 全部转调状态机 |
| `discovery/discovery.go` | `appContainer` 负责开关（`SetHealthCheck`）、策略（`SetHealthPolicy`）与时钟注入（`SetClock`） |
| `health-check-http/http-check.go` | 主动探测，`ProbeSuccess/ProbeFail` 写入状态机 |
| `drivers/discovery/static/config.go` | `HealthConfig` 新增 `fail_threshold`、`success_threshold`、`eject_duration`，`Validate()` 统一校验 |

来源区分：主动一侧遍历的是本仓库的 `discovery.INode`，直接调用 `ProbeSuccess/ProbeFail`；
被动一侧只拿到 eosc 的 `eocontext.INode`，接口无法加参数，调用经 `discovery.Node` 转发后落到
`_BaseNode.Down()`，由实现选定为“被动失败”。被动一侧没有新增任何 `Up()` 调用：
round-robin 在只有一个节点时直接返回它（不看状态），在那里补 `Up` 会把冷却期中的节点拉回。

## 状态转换表

| 当前阶段 | 事件 | 结果 |
| --- | --- | --- |
| Running | 失败（探测或被动） | `failCount++`；达到 `FailThreshold` → Down |
| Running | 探测成功 | `failCount` 清零，保持 Running |
| Down（冷却期 `[downAt, downAt+EjectDuration)`） | 探测成功 | 不恢复、不计数 |
| Down（冷却期） | 失败 | 仅把成功计数清零，不推迟冷却期结束 |
| Down（冷却期结束） | 探测成功 | `successCount++`；达到 `SuccessThreshold` → Running |
| Down（冷却期结束） | 失败 | 仅把已累计的 `successCount` 清零，`ejectEnd` 不变 |
| Leave | 任何健康事件 | 不参与计数 |

冷却期内又出现失败之所以不推迟结束时间：下线前发出的请求会在下线后陆续失败返回，
若每次都顺延，恢复时间就取决于在途请求的数量。

对外状态仍只有 `Running`、`Down`、`Leave` 三种；冷却期、恢复中等内部阶段都映射为 `Down`。
`round-robin.Next` 只跳过 `Status()==Down`，`session-keep` 只复用 `Status()==Running`，读到的都是映射后的值。
仓库内目前没有调用 `Leave` 的地方；`Leave` 的进入方式维持现状（显式 `Leave()`），离开方式为一次成功信号。

## 默认值与兼容关系

`FailThreshold`、`SuccessThreshold`、`EjectDuration` 零值按默认处理：

- `FailThreshold = 1`
- `SuccessThreshold = 1`
- `EjectDuration = 0`

旧配置里三者都是零值，因此行为等价于“一次失败即下线、一次探测成功即恢复”，与改动前一致。

唯一的差异在开关上：旧实现关闭健康检查期间 `Down` 照样写入 `Status`，只是被
`appContainer.status` 屏蔽，重新开启后陈旧的 `Down` 立刻显现。新实现在关闭期间
不记录任何事件，开启时所有节点从 `Running` 与零计数起步。

配置说明：

- `eject_duration` 与 `period` 一样以秒为单位。
- 三个新字段均为可选；`FailThreshold`、`SuccessThreshold` 为负时拒绝，
  `EjectDuration` 为负时拒绝。

## 配置校验与更新路径

`static` 工厂用 `drivers.NewFactory[Config](Create, CheckConfig)` 注册，`Create` 与 `CheckConfig`
共用 `Config.Validate()`，`static.Reset` 在提交前调用同一个 `Validate()`，两条路径给出同样的错误。
`NewHeathCheckHandler` 现在返回的 `reset` 错误会被传播而不是丢弃。

`static.Reset` 先校验、后生效、最后才替换 `s.cfg`。因此：

- 更新失败时 `s.cfg`、正在运行的探测器和各节点状态都保持原样；
- 再提交同一份配置不会被 `reflect.DeepEqual(cfg, s.cfg)` 当成无变化而静默跳过。

## 重复计数的消除

HTTP 路由链路：`HttpContext.SendTo` → `fasthttp_client.ProxyTimeout` 出错时已调用一次 `node.Down()`，
`SendTo` 把同一个错误返回给 `http-complete/complete.go`，旧代码在后者里又调用一次。

选定做法：**保留 `ProxyTimeout` 的调用，删除 `http-complete/complete.go` 里的 `node.Down()`。**

理由是 gRPC-to-http 的 `complete.go` 直接调用 `ProxyTimeout` 且自身不调用 `Down`：若选择让
`ProxyTimeout` 不再记录、由各调用方负责，这条链路会漏计（一次失败都没有被计入）。
被放弃的做法（`ProxyTimeout` 不记录、各调用方负责）会在 gRPC-to-http 链路上漏计。

同样把失败记录收敛到唯一位置：`dubbo2-to-http` 的 `send()` 记录一次，`http-to-dubbo2` 与
`http-to-gRPC` 的调用方不再重复记录。其余被动来源（`websocket.DialWithTimeout`、
`grpc_context.Invoke`、`http-to-dubbo2` 的 `client.dial`、`http-to-gRPC` 的 `dial`）各自记一次。

## 探测交错

`HeathCheckHandler.reset` 先启动新探测器再 `Stop` 旧的，两轮探测可能重叠。
`check` 用 `http.NewRequestWithContext(h.ctx, ...)` 绑定探测器自己的 ctx，并在每次写入结果前检查
`h.ctx.Err()`：旧探测器在 `Stop` 之后返回的结果，无论成功还是因取消而失败，都不计入任何节点。

## 日志

每次状态转换输出一条日志，带节点 `ip:port`、触发来源（`probe`/`passive`/`up`/`leave`）、
当时的连续计数和冷却期结束时间。单次失败若未触发转换不额外刷日志。

探测出错时直接 `log.Error`，但 `net/http` 的 `url.Error` 会带出完整 URL（query 里可能放着令牌），
所以日志只保留 scheme、节点地址与路径。状态码不符的分支不再是 `log.Error(nil)`，
改为输出节点与实际状态码。

## 读取状态的同步手段

`NodeHealth` 用一把小锁（`sync.Mutex`）保护阶段、计数与冷却期时刻；`Status()`/`Snapshot()` 只读也因此安全。
`appContainer` 的开关用原子变量，策略与时钟注入用容器锁加节点锁。因此在竞态检测下并发调用
`Up`、`Down`、`ProbeSuccess`、`ProbeFail`、`Status` 均通过。

## 测试

- `discovery/health_test.go`：阈值/冷却期/恢复、下线期间失败不推迟冷却期、同刻栅栏、
  零值默认与开关、并发竞态。
- `health-check-http/http-check_test.go`：`httptest` 编排旧探测器阻塞→更新配置→放行旧请求 200，
  断言成功计数仍为 0 且新探测器冷却期结束后两次成功恢复；日志脱敏。
- `drivers/discovery/static/config_test.go`：非法值、创建与重置路径错误一致、失败后可重试。
- `node/http-context/sendto_health_test.go`：单节点、retry=2 三次失败后仍 `Running`，下一次失败才下线。
