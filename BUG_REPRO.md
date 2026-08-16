# Bug Reproduction

## 包的性质

当前 test_model_fix 保存的是被测模型修复后的结果源码，不是初始含 Bug 源码。要复现原始缺陷，必须检出下面固定的 parent SHA；不要在当前修复结果源码上期待重新出现修复前失败。生成系统使用的可信验证补丁和完整验证日志仅在本地留存，不提交到结果分支。

## 问题现象

离线补传在丢数据，帮我修掉。

终端断网时上报会先缓存在本地，恢复后调 POST /api/v1/sync/replay 补传。现在只要有补传不成功的条目，账就完全乱了：

1. 只缓存一条后端受理不了的报文（比如缺定位，或者报文本身损坏），补传返回 {"uploaded":1,"failed":1,"skipped":0} —— 一条记录同时被算成成功一条、失败一条。
2. 再查 GET /api/v1/sync/{id}，这条明明没补传成功的记录显示 status=uploaded、uploaded_at 有值、last_error 是空的。失败原因直接被抹掉了，运维根本查不到为什么没上去。
3. 对应的异常事件在系统里压根没生成，但这条缓存记录已经从待补传队列里消失，再也不会重试。
4. 重试预算也失效了：反复调补传，attempts 一直停在 1，永远到不了配置的 sync_max_attempts，也永远不会落到 failed 状态。
5. 混合批次更明显：缓存两条（一条能受理、一条不能），补传返回 uploaded=2、failed=1，两条记录的状态都是 uploaded。

结果就是断网期间的部分上报静默丢失，前台以为都传上去了，对账时才发现少了事件。

复现：POST /api/v1/sync/cache 缓存一条后端受理不了的报文，POST /api/v1/sync/replay 补传一次，看返回的三个计数和 GET /api/v1/sync/{id} 的状态。

期望行为：
- 一批补传里每条缓存记录只能计入 uploaded / failed / skipped 中的一个桶，三者之和等于本批处理的条数；
- 补传失败的记录不能标记成 uploaded：status 不能是 uploaded、uploaded_at 必须为空、last_error 必须保留失败原因、attempts 每次补传递增，并且留在待补传队列里继续重试直到达到最大重试次数；
- 能受理的记录照常标记 uploaded。

仓库里已有的测试能覆盖到这个行为。修完请保证 go test ./... 全绿。

## 含 Bug 版本

- 仓库：11DingKing/goZZS-03
- 仓库地址：https://github.com/11DingKing/goZZS-03.git
- parent SHA：ef2793d16e25cfa88e69acbb3d8537c542425cff

## 复现步骤

```bash
git clone -- https://github.com/11DingKing/goZZS-03.git bug-repro
cd bug-repro
git checkout --detach ef2793d16e25cfa88e69acbb3d8537c542425cff
go test ./internal/transport/http/ -run "TestHTTP_ReplayKeepsUnprocessableReportInTheQueue|TestHTTP_ReplayCountsMixedBatchPerEntry|TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts" -count=1 -v
```

## 双架构完整错误信息

### linux/amd64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/transport/http/ -run "TestHTTP_ReplayKeepsUnprocessableReportInTheQueue|TestHTTP_ReplayCountsMixedBatchPerEntry|TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts" -count=1 -v
=== RUN   TestHTTP_ReplayKeepsUnprocessableReportInTheQueue
    sync_replay_test.go:92: uploaded = 1, want 0: map[failed:1 skipped:0 uploaded:1]
--- FAIL: TestHTTP_ReplayKeepsUnprocessableReportInTheQueue (0.01s)
=== RUN   TestHTTP_ReplayCountsMixedBatchPerEntry
    sync_replay_test.go:126: uploaded = 2, want 1: map[failed:1 skipped:0 uploaded:2]
--- FAIL: TestHTTP_ReplayCountsMixedBatchPerEntry (0.00s)
=== RUN   TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts
    sync_replay_test.go:155: pass 1: uploaded = 1, want 0: map[failed:1 skipped:0 uploaded:1]
--- FAIL: TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts (0.00s)
FAIL
FAIL	github.com/reserve/patrol-dispatch/internal/transport/http	0.050s
FAIL

```

stderr：

```text
(empty)
```

### linux/arm64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/transport/http/ -run "TestHTTP_ReplayKeepsUnprocessableReportInTheQueue|TestHTTP_ReplayCountsMixedBatchPerEntry|TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts" -count=1 -v
=== RUN   TestHTTP_ReplayKeepsUnprocessableReportInTheQueue
    sync_replay_test.go:92: uploaded = 1, want 0: map[failed:1 skipped:0 uploaded:1]
--- FAIL: TestHTTP_ReplayKeepsUnprocessableReportInTheQueue (0.00s)
=== RUN   TestHTTP_ReplayCountsMixedBatchPerEntry
    sync_replay_test.go:126: uploaded = 2, want 1: map[failed:1 skipped:0 uploaded:2]
--- FAIL: TestHTTP_ReplayCountsMixedBatchPerEntry (0.00s)
=== RUN   TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts
    sync_replay_test.go:155: pass 1: uploaded = 1, want 0: map[failed:1 skipped:0 uploaded:1]
--- FAIL: TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts (0.00s)
FAIL
FAIL	github.com/reserve/patrol-dispatch/internal/transport/http	0.002s
FAIL

```

stderr：

```text
(empty)
```

## 通过条件

通过标准（bugfix）：
1. 定向复现命令在修复后全部通过：
   go test ./internal/transport/http/ -run 'TestHTTP_ReplayKeepsUnprocessableReportInTheQueue|TestHTTP_ReplayCountsMixedBatchPerEntry|TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts' -count=1 -v
2. 全量回归通过：go test ./... -count=1（本仓库全量可跑，未做范围收敛）
3. go build ./... 与 go vet ./... 均为 exit 0
4. linux/amd64 与 linux/arm64 两个架构下上述命令均通过
5. 断言的是公开 HTTP 行为：/api/v1/sync/replay 返回的 uploaded / failed / skipped 计数，以及 /api/v1/sync/{id} 的 status、attempts、last_error、uploaded_at
6. 不得通过修改或跳过测试、放宽断言使结果变绿
