# 上传解密接入设计（WeKnora）

日期：2026-12-16
范围：只改 WeKnora（`/home/hgq/ysai_demo/ysai-agent-llm-wiki/WeKnora`）。解密服务 ysai-decryption 不改。

## 意图

公司文档经亿赛通加密，只有 WPS 能看。知识库里"添加文档"的上传文件和上传文件夹，要先经解密机解密，明文才能进入解析、切块、检索。解密失败就不解析，不能把密文当正文。用户下载和预览时拿到的是明文。

## 目标

1. 上传文件、上传文件夹都先解密再入库。
2. 明文存入 WeKnora 存储，下载和预览返回明文。
3. 解密失败时上传被拒，不入库、不解析，界面显示失败原因。
4. 其他类型的文件不受影响。

## 非目标

- 不保留 Word/PDF 原格式。解密服务对 Word/PDF 只返回纯文本，WeKnora 按 txt 存。以后要保留格式再单独做。
- 不判断文件是不是密文。
- 不改解密服务。
- 不覆盖 URL 导入和聊天附件。
- 不改前端。
- 不做回填。知识库里没有存量密文文档。
- 不改数据源同步的失败处理。数据源同步暂时没用。它和 IM 附件顺带被覆盖，一个解不开的文件会按现有逻辑卡住这一轮同步（`datasource_service.go:1258-1264`）。以后要用再改。

## 反目标

- 密文进入解析流程。
- 明文内容出现在日志里。
- 解密服务没配置时，现有行为发生变化。

## 约束（已核实）

WeKnora：

- 上传文件和上传文件夹是同一个接口 `POST /api/v1/knowledge-bases/:id/knowledge/file`。文件夹上传逐个文件发请求，把相对路径放在 `fileName` 里，服务端拆成目录和文件名（`internal/application/service/knowledge_create.go:48-57`）。
- 存盘原样保存字节（`internal/application/service/file/local.go:52-106`，MinIO 同理）。下载（`internal/handler/knowledge.go:2103`）和预览（`:2153`）直接返回存储里的文件，文件名取 `knowledge.FileName`，Content-Type 按文件名推断（`internal/filetransport/response.go:31`）。
- 上传大小上限默认 50MB。
- nginx 的 `proxy_read_timeout` 是 3600 秒（`frontend/nginx-api-proxy.conf:28`），Go 服务没有读写超时。上传请求可以等这么久。
- 上传面板会显示接口返回的错误消息（`frontend/src/stores/uploadTasksState.ts:235`）。
- 数据源同步（`internal/application/service/datasource_service.go:1923`）和 IM 附件（`internal/im/service.go:3585`）直接调用同一个 `CreateKnowledgeFromFile`。
- URL 导入在 worker 里下载后存盘（`internal/application/service/knowledge_process.go:4250-4307`），不经过这个函数。聊天附件走独立任务链（`internal/handler/session/temporary_document.go:30`）。

解密服务：

- `POST /v1/decrypt`，`Authorization: Bearer <token>`，multipart 字段 `file`、`userid`、`agent_id`、`session_id`、`request_id`。
- 成功响应 JSON：`ok: true`、`job_id`、`handler_id`、`source_name`、`parts: [{name, visible, media_type, filename, base64}]`。
- 失败响应 JSON：`ok: false`、`code`、`message`。HTTP 401 表示 token 无效，503 表示服务端没配 token。
- 认的扩展名：xlsx、xlsm、xls、et、ett、docx、doc、wps、wpt、pdf。WeKnora 不收 ett 和 wpt，所以实际会碰到 8 种：xlsx、xlsm、xls、et、docx、doc、wps、pdf。
- 输出：Excel 返回 `.xlsx`（xlsm 保留 `.xlsm`）；Word 和 PDF 返回纯文本 `.txt`。文件名是 `{原基本名}-decrypted.{扩展名}`。
- Excel 有两级退回：SaveAs 失败时用 openpyxl 按单元格值重建 `.xlsx`（xlsm 也会变成 xlsx）；重建也失败时返回一个 `.csv`（`ysai-decryption/app/handlers/excel_workbook.py:293-338`）。
- 串行：全局锁，workers=1，单文件上限 50MB。
- `DECRYPT_TIMEOUT_SECONDS` 在服务端没有生效，超时只能在 WeKnora 侧控制。
- 只绑 `127.0.0.1:8765`。WeKnora app 在容器里，容器内的 `127.0.0.1` 不是宿主机。网络打通是部署前提，不在代码里解决。

## 方案

### 选定：存盘前解密，接在 `createKnowledgeFromFile`

位置在类型校验之后、算哈希之前（`internal/application/service/knowledge_create.go:87-98` 之间）。读出上传字节，调解密，用明文重建一个 `multipart.FileHeader` 和文件名。之后的哈希、去重、配额、存盘、入队全部基于明文，不用再改别的地方。

覆盖：上传接口（文件和文件夹）、数据源同步、IM 附件。

### 考虑过没选的

- 只改 HTTP 上传 handler：数据源同步和 IM 绕过它，覆盖不全，没有别的好处。
- 在解析 worker（`convert`）里解密：下载和预览还是密文，和目标相反。
- 在 docreader 里解密：anydoc、simple 引擎不经过它，明文也不落存储。
- 在前端解密：解密要在 Windows 解密机上做，浏览器做不了。
- 按文件头判断是不是密文：用户决定不做判断。

## 已定的行为

1. 触发条件：扩展名属于那 8 种，并且解密服务已配置（URL 和 token 都非空）。
2. 未配置：不解密，行为和现在完全一样，记一条警告日志。
3. 其他扩展名：不解密，原样入库。
4. 文件名：保留原基本名，扩展名换成明文的。`报告.docx` 存成 `报告.txt`，`报表.xls` 存成 `报表.xlsx`。不加 `-decrypted`。文件夹路径不变。
   扩展名取解密服务返回的那个 part 的扩展名，不查表。Excel 退回出来的 `.csv` 也算解密成功，按 `.csv` 存。
5. 失败处理，都不入库：
   - 解密服务返回 `ok: false`：HTTP 400，消息带服务的 code 和 message，例如 `解密失败(open_failed): ...`。
   - 连不上或超时：HTTP 503，消息"解密服务不可用，请稍后重试"。
   - HTTP 401 或 503（服务端没配 token）：HTTP 500，消息"解密服务鉴权或配置异常"。
   - 响应不是合法 JSON、parts 为空、base64 无效：HTTP 500，消息"解密服务返回异常"。
6. 超时：WeKnora 侧 `DECRYPT_TIMEOUT_SECONDS`，默认 300 秒。超时时间要覆盖解密服务排队等待的时间。
7. 审计字段：`userid` 传上下文里的用户 ID（`types.UserIDContextKey`，没有就传租户 ID），`request_id` 传 `types.RequestIDFromContext(ctx)`，`agent_id` 和 `session_id` 留空。
8. 不把明文内容写进日志。

## 配置

环境变量，app 容器通过 `env_file` 读 `.env`：

- `DECRYPT_SERVICE_URL`
- `DECRYPT_SERVICE_TOKEN`
- `DECRYPT_TIMEOUT_SECONDS`（默认 300）

在 `.env.example` 里加说明。变量名和 ysai-agent 保持一致。

## 代码落点

- 新增 `internal/infrastructure/decrypt/`：客户端。`FromEnv()` 读配置，`Decrypt(ctx, filename, data, meta)` 发请求并解析响应。错误用稳定的哨兵类型区分"服务不可用"和"文件解密失败"。用独立的 `http.Client`，不挂面向用户输入的 SSRF 出站校验（`utils.SSRFSafeDialContext`）。
- `internal/application/service/knowledge_create.go`：插入解密调用。成功后用同包已有的 `bytesToFileHeader`（`datasource_service.go:2073`）重建 `FileHeader`，并更新 `fileName`。失败返回 `werrors` 的 `AppError`。
- 不改 `NewKnowledgeService` 的构造函数：配置从环境变量读，不注入新依赖。

## 测试

- 客户端单测：`httptest` 假服务，覆盖成功、`ok: false`、401、500、非 JSON、parts 为空、超时。
- 服务层单测：复用 `knowledge_create_test.go` 里的 stub。覆盖：
  - docx 上传后入库的是 txt，内容是明文。
  - 文件夹上传保留目录。
  - 解密失败时不创建记录，返回对应错误。
  - 未配置时不解密。
  - md 上传不解密。
- 现有测试不能挂。

## 部署前提（不在代码里）

- 容器到解密服务的网络要通。
- 解密服务串行，文件夹上传会排队。
- 明文落在 WeKnora 存储、分块、向量库和模型请求里。

## 留给实现者

- 错误消息的措辞和 HTTP 状态码可以微调，映射关系不变。
- 重建后的 `FileHeader` 的 Content-Type 是 `application/octet-stream`。下载和预览按文件名给 Content-Type，不依赖它。确认 MinIO 存储路径下预览正常。
- 确认 4xx/5xx 响应体里的 message 能透传到上传面板。
- xlsm 解密后通常是 xlsm，也可能是重建出来的 xlsx。anydoc 把 xlsm 当 xlsx 处理（`internal/infrastructure/docparser/anydoc/anydoc.go:151`），docreader 的 markitdown 也认 xlsm。解析结果要实测一次。
- 解密后的明文大小和上传大小不同，配额按明文大小算。
- 去重基于明文哈希：同一份明文传两次会被判重复。
